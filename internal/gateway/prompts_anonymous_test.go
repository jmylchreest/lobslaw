package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	jwtlib "github.com/golang-jwt/jwt/v5"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/pkg/auth"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestRESTAnonymousPromptOwnership(t *testing.T) {
	t.Parallel()
	for _, owner := range []string{"tg-123", "alice", "anon", "", types.AnonymousPromptOwner} {
		t.Run(owner, func(t *testing.T) {
			t.Parallel()
			reg := NewPromptRegistry()
			p, err := reg.Create(NewPrompt{RaisedFor: owner, TurnID: "turn", Reason: "approval", TTL: time.Minute})
			if err != nil {
				t.Fatal(err)
			}
			srv := NewServer(RESTConfig{Prompts: reg}, nil)
			want := http.StatusNotFound
			if owner == types.AnonymousPromptOwner {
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
	for _, subject := range []string{types.AnonymousUserID, types.AnonymousPromptOwner} {
		for _, required := range []bool{true, false} {
			srv := NewServer(RESTConfig{JWTValidator: validator, RequireAuth: required, DefaultScope: "public"}, nil)
			req := httptest.NewRequest(http.MethodGet, "/v1/prompts/x", nil).WithContext(context.Background())
			req.Header.Set("Authorization", "Bearer "+sign(subject))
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
}

func TestRESTRejectsLegacyAnonymousBinding(t *testing.T) {
	validator, err := auth.NewValidator(auth.Config{AllowHS256: true, HS256Secret: restTestSecret})
	if err != nil {
		t.Fatal(err)
	}
	token := jwtlib.NewWithClaims(jwtlib.SigningMethodHS256, jwtlib.MapClaims{"sub": "old-user", "scope": "owner"})
	signed, err := token.SignedString([]byte(restTestSecret))
	if err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{"anon", "alice"} {
		srv := NewServer(RESTConfig{JWTValidator: validator, Identity: identity.NewResolver(map[string]string{"old-user": owner}), Users: []config.UserConfig{{ID: owner}}}, nil)
		req := httptest.NewRequest(http.MethodGet, "/v1/prompts/x", nil)
		req.Header.Set("Authorization", "Bearer "+signed)
		claims, err := srv.authenticateRequest(req)
		if owner == "anon" {
			if err == nil {
				t.Error("retained binding authenticated as anonymous", claims)
			}
		} else if err != nil || claims.Claims.UserID != "alice" {
			t.Errorf("legitimate binding: claims=%+v err=%v", claims, err)
		}
		if err := srv.logins.put(&loginSession{ID: "retained", UserID: owner}); err != nil {
			t.Fatal(err)
		}
		req = httptest.NewRequest(http.MethodGet, "/v1/prompts/x", nil)
		req.AddCookie(&http.Cookie{Name: LoginCookieName, Value: "retained"})
		claims, err = srv.authenticateRequest(req)
		if owner == "anon" {
			if err == nil {
				t.Error("retained login authenticated as anonymous", claims)
			}
		} else if err != nil || claims.Claims.UserID != "alice" {
			t.Errorf("legitimate login: claims=%+v err=%v", claims, err)
		}
	}
}
