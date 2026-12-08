package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	jwtlib "github.com/golang-jwt/jwt/v5"

	"github.com/jmylchreest/lobslaw/pkg/auth"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestRESTAnonymousPromptOwnership(t *testing.T) {
	t.Parallel()
	for _, owner := range []string{"tg-123", "alice", "anon", ""} {
		t.Run(owner, func(t *testing.T) {
			t.Parallel()
			reg := NewPromptRegistry()
			p, err := reg.Create(NewPrompt{RaisedFor: owner, TurnID: "turn", Reason: "approval", TTL: time.Minute})
			if err != nil {
				t.Fatal(err)
			}
			srv := NewServer(RESTConfig{Prompts: reg}, nil)
			want := http.StatusNotFound
			if owner == types.AnonymousUserID {
				want = http.StatusOK
			}
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				path := "/v1/prompts/" + p.ID
				if method == http.MethodPost {
					path += "/resolve"
				}
				req := httptest.NewRequest(method, path, strings.NewReader(`{"approve":true}`))
				w := httptest.NewRecorder()
				srv.handlePrompt(w, req)
				if w.Code != want {
					t.Fatalf("%s prompt for %q: status %d, want %d", method, owner, w.Code, want)
				}
			}
			snap, err := reg.Get(p.ID)
			if err != nil {
				t.Fatal(err)
			}
			decision := PromptPending
			if want == http.StatusOK {
				decision = PromptApproved
			}
			if snap.Decision != decision {
				t.Fatalf("decision=%v, want %v", snap.Decision, decision)
			}
		})
	}
}

func TestRESTPromptVisibilityRequiresCaller(t *testing.T) {
	t.Parallel()
	srv := NewServer(RESTConfig{}, nil)
	for _, authn := range []requestAuth{
		{},
		{Claims: &types.Claims{UserID: "alice"}},
		{Claims: &types.Claims{UserID: types.AnonymousUserID}},
		{Claims: &types.Claims{UserID: types.AnonymousUserID}, FromPeer: true},
	} {
		if srv.promptVisible(&Prompt{}, authn) {
			t.Fatal("unowned prompt visible")
		}
	}
	if !srv.promptVisible(&Prompt{RaisedFor: "alice"}, requestAuth{Claims: &types.Claims{UserID: "alice"}}) {
		t.Fatal("caller cannot see their own prompt")
	}
}

func TestRESTTokenCannotClaimTheAnonymousID(t *testing.T) {
	t.Parallel()
	validator, err := auth.NewValidator(auth.Config{AllowHS256: true, HS256Secret: restTestSecret})
	if err != nil {
		t.Fatal(err)
	}
	sign := func(sub string) string {
		tok := jwtlib.NewWithClaims(jwtlib.SigningMethodHS256, jwtlib.MapClaims{
			"sub": sub, "scope": "owner", "exp": time.Now().Add(time.Hour).Unix(),
		})
		s, err := tok.SignedString([]byte(restTestSecret))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	for _, required := range []bool{true, false} {
		srv := NewServer(RESTConfig{JWTValidator: validator, RequireAuth: required, DefaultScope: "public"}, nil)
		req := httptest.NewRequest(http.MethodGet, "/v1/prompts/x", nil).WithContext(context.Background())
		req.Header.Set("Authorization", "Bearer "+sign(types.AnonymousUserID))
		claims, err := srv.authenticate(req, required)
		if required {
			if err == nil {
				t.Fatal("required auth accepted a token for the reserved anonymous id")
			}
			continue
		}
		if err != nil || claims.UserID != types.AnonymousUserID || claims.Scope != "public" {
			t.Fatalf("optional auth: claims=%+v err=%v, want anonymous claims in the default scope", claims, err)
		}
		req.Header.Set("Authorization", "Bearer "+sign("alice"))
		if claims, err := srv.authenticate(req, required); err != nil || claims.UserID != "alice" || claims.Scope != "owner" {
			t.Fatalf("real token: claims=%+v err=%v", claims, err)
		}
	}
}
