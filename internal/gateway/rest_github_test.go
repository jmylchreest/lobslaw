package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestGitHubAccountAuthentication(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, subject string
		identity      *turn.Identity
		authRequired  bool
		disabled      bool
		want          int
	}{
		{name: "anonymous", authRequired: true, want: http.StatusUnauthorized},
		{name: "local anonymous", want: http.StatusUnauthorized},
		{name: "bot token", subject: "bot:worker", want: http.StatusForbidden},
		{name: "bot turn", subject: "alice@idp", identity: &turn.Identity{Principal: identity.Bot("worker"), BotID: "worker", BotOwner: identity.User("alice")}, want: http.StatusForbidden},
		{name: "shared turn", subject: "alice@idp", identity: &turn.Identity{Principal: identity.User("alice"), Shared: true}, want: http.StatusForbidden},
		{name: "disabled", subject: "alice@idp", disabled: true, want: http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			calls := 0
			cfg := RESTConfig{RequireAuth: tc.authRequired, JWTValidator: webAuthValidator(t), Users: enrolledAlice(), Identity: identity.NewResolver(nil)}
			if !tc.disabled {
				cfg.GitHub = func(context.Context, *types.Claims, string) (any, error) { calls++; return nil, nil }
			}
			s := NewServer(cfg, nil)
			mux := http.NewServeMux()
			s.registerRoutes(mux)
			for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
				r := httptest.NewRequest(method, "/v1/github", nil)
				if tc.subject != "" {
					r.Header.Set("Authorization", "Bearer "+mintJWTWith(t, tc.subject, nil))
				}
				if tc.identity != nil {
					r = r.WithContext(turn.WithIdentity(r.Context(), *tc.identity))
				}
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, r)
				if w.Code != tc.want || calls != 0 {
					t.Fatalf("%s: status=%d body=%s calls=%d", method, w.Code, w.Body, calls)
				}
			}
		})
	}
}

func TestGitHubAccountUsesSignedInUserAndCookieCSRF(t *testing.T) {
	t.Parallel()
	connections := map[string]bool{"alice": true}
	cfg := RESTConfig{RequireAuth: true, Users: append(enrolledAlice(), config.UserConfig{ID: "bob"}), GitHub: func(_ context.Context, claims *types.Claims, operation string) (any, error) {
		switch operation {
		case "status":
			return map[string]any{"connected": connections[claims.UserID], "login": claims.UserID + "-gh"}, nil
		case "connect":
			connections[claims.UserID] = true
			return map[string]string{"url": "https://github.com/login/device", "code": "ABCD-EFGH"}, nil
		case "disconnect":
			delete(connections, claims.UserID)
		default:
			t.Fatalf("unexpected operation %s", operation)
		}
		return nil, nil
	}}
	s := NewServer(cfg, nil)
	for _, user := range []string{"alice", "bob"} {
		if err := s.logins.put(&loginSession{ID: user, UserID: user, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	request := func(method, user, origin string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://console/v1/github?user=alice&owner=user:alice", strings.NewReader(`{"user":"alice","owner":"user:alice"}`))
		r.AddCookie(&http.Cookie{Name: LoginCookieName, Value: user})
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		s.handleGitHub(w, r)
		if w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal("connection response may be cached")
		}
		return w
	}
	w := request(http.MethodGet, "bob", "")
	var status struct {
		Connected bool
		Login     string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil || w.Code != http.StatusOK || status.Connected || status.Login != "bob-gh" {
		t.Fatalf("other account leaked: %d %s %v", w.Code, w.Body, err)
	}
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		for _, origin := range []string{"", "http://elsewhere"} {
			if w := request(method, "bob", origin); w.Code != http.StatusForbidden || !connections["alice"] || connections["bob"] {
				t.Fatalf("CSRF accepted: %s %s %d %s", method, origin, w.Code, w.Body)
			}
		}
	}
	if w := request(http.MethodPost, "bob", "http://console"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "ABCD-EFGH") || !connections["bob"] {
		t.Fatalf("connect: %d %s", w.Code, w.Body)
	}
	if w := request(http.MethodDelete, "bob", "http://console"); w.Code != http.StatusNoContent || connections["bob"] || !connections["alice"] {
		t.Fatalf("disconnect changed another user: %d %s", w.Code, w.Body)
	}
	if w := request(http.MethodGet, "alice", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "alice-gh") {
		t.Fatalf("owner status: %d %s", w.Code, w.Body)
	}
	if w := request(http.MethodPatch, "alice", "http://console"); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("unexpected method: %d", w.Code)
	}
}

func TestGitHubToolsInConsoleCatalogue(t *testing.T) {
	t.Parallel()
	registry := tools.NewRegistry()
	for _, def := range tools.GitHubToolDefs() {
		if err := registry.Register(def); err != nil {
			t.Fatal(err)
		}
	}
	s := NewServer(RESTConfig{RequireAuth: true, JWTValidator: webAuthValidator(t), Tools: githubTestCatalogue{registry}}, nil)
	r := httptest.NewRequest(http.MethodGet, "/v1/tools", nil)
	r.Header.Set("Authorization", "Bearer "+mintJWTWith(t, "alice", nil))
	w := httptest.NewRecorder()
	s.handleTools(w, r)
	var out struct{ Tools []ToolInfo }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK || len(out.Tools) != len(tools.GitHubToolDefs()) {
		t.Fatalf("catalogue: %d %s %v", w.Code, w.Body, err)
	}
	for _, def := range tools.GitHubToolDefs() {
		found := false
		for _, tool := range out.Tools {
			found = found || tool.Name == def.Name
		}
		if !found {
			t.Fatalf("missing %s", def.Name)
		}
	}
}

type githubTestCatalogue struct{ registry *tools.Registry }

func (c githubTestCatalogue) List() []ToolInfo {
	var out []ToolInfo
	for _, def := range c.registry.List() {
		out = append(out, ToolInfo{Name: def.Name, Description: def.Description})
	}
	return out
}
