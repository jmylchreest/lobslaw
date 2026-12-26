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
	for _, owner := range []string{"tg-123", "alice", "anon", "", "anonymous:\x00"} {
		t.Run(owner, func(t *testing.T) {
			t.Parallel()
			reg := NewPromptRegistry()
			p, err := reg.Create(NewPrompt{RaisedFor: owner, TurnID: "turn", Reason: "approval", TTL: time.Minute})
			if err != nil {
				t.Fatal(err)
			}
			srv := NewServer(RESTConfig{DefaultScope: "public", Prompts: reg, JWTValidator: webAuthValidator(t)}, nil)
			want := http.StatusNotFound
			for _, token := range []string{"", "invalid", mintJWTWith(t, types.AnonymousUserID, nil)} {
				for _, method := range []string{http.MethodGet, http.MethodPost} {
					path := "/v1/prompts/" + p.ID
					unknownPath := "/v1/prompts/unknown"
					if method == http.MethodPost {
						path += "/resolve"
						unknownPath += "/resolve"
					}
					request := func(path string) *httptest.ResponseRecorder {
						req := httptest.NewRequest(method, path, strings.NewReader(`{"approve":true}`))
						req.RemoteAddr = "127.0.0.1:1234" // anonymous prompt access is loopback-only
						if token != "" {
							req.Header.Set("Authorization", "Bearer "+token)
						}
						w := httptest.NewRecorder()
						srv.handlePrompt(w, req)
						return w
					}
					w, unknown := request(path), request(unknownPath)
					if w.Code != want || w.Code != unknown.Code || w.Body.String() != unknown.Body.String() {
						t.Fatalf("%s prompt for %q: %d %s, unknown: %d %s", method, owner, w.Code, w.Body.String(), unknown.Code, unknown.Body.String())
					}
				}
			}
			snap, err := reg.Get(p.ID)
			if err != nil {
				t.Fatal(err)
			}
			if snap.Decision != PromptPending {
				t.Fatalf("decision=%v, want pending", snap.Decision)
			}
		})
	}
}

func TestRESTPromptVisibilityRequiresCaller(t *testing.T) {
	t.Parallel()
	srv := NewServer(RESTConfig{}, nil)
	if srv.promptVisible(nil, requestAuth{Claims: &types.Claims{UserID: "alice"}}) {
		t.Fatal("nil prompt visible")
	}
	for _, authn := range []requestAuth{
		{},
		{Claims: &types.Claims{}},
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
	for _, subject := range []string{types.AnonymousUserID} {
		for _, required := range []bool{true, false} {
			srv := NewServer(RESTConfig{JWTValidator: validator, RequireAuth: required, DefaultScope: "public"}, nil)
			req := httptest.NewRequest(http.MethodGet, "/v1/prompts/x", nil).WithContext(context.Background())
			req.RemoteAddr = "127.0.0.1:1234" // the reserved-id fallback is loopback-gated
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

func TestRESTAuthenticatedPromptOwner(t *testing.T) {
	t.Parallel()
	for _, required := range []bool{false, true} {
		for _, owner := range []string{"alice", "anonymous:\x00"} {
			registry := NewPromptRegistry()
			p, err := registry.Create(NewPrompt{RaisedFor: owner, TTL: time.Minute})
			if err != nil {
				t.Fatal(err)
			}
			srv := NewServer(RESTConfig{Prompts: registry, JWTValidator: webAuthValidator(t), RequireAuth: required}, nil)
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				path := "/v1/prompts/" + p.ID
				if method == http.MethodPost {
					path += "/resolve"
				}
				r := httptest.NewRequest(method, path, strings.NewReader(`{"approve":true}`))
				r.Header.Set("Authorization", "Bearer "+mintJWTWith(t, owner, nil))
				w := httptest.NewRecorder()
				srv.handlePrompt(w, r)
				if w.Code != http.StatusOK {
					t.Fatalf("%s owner %q: %d %s", method, owner, w.Code, w.Body.String())
				}
			}
			snap, err := registry.Get(p.ID)
			if err != nil || snap.Decision != PromptApproved {
				t.Fatalf("owner approval missing: %+v, err=%v", snap, err)
			}
		}
	}
}
