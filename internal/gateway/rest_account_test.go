package gateway

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/pkg/config"
)

func TestAccountBoundary(t *testing.T) {
	t.Parallel()
	const alice, zoe = "alice", "user:zoë"
	s := NewServer(RESTConfig{RequireAuth: true, Users: []config.UserConfig{{ID: alice}, {ID: zoe}}}, nil)
	for token, user := range map[string]string{"alice-tab": alice, "zoe-tab": zoe} {
		if err := s.logins.put(&loginSession{ID: token, UserID: user, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, cookie, header string
		want                 int
	}{
		{"the account signed in", "zoe-tab", url.PathEscape(zoe), http.StatusNoContent},
		{"another account's page", "zoe-tab", alice, http.StatusPreconditionFailed},
		{"a client that names no account", "zoe-tab", "", http.StatusNoContent},
		{"a header that can't be read", "zoe-tab", "%zz", http.StatusPreconditionFailed},
		{"a sign-in that has ended", "ended", alice, http.StatusNoContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reached := false
			route := s.accountBoundary(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				reached = true
				w.WriteHeader(http.StatusNoContent)
			}))
			r := httptest.NewRequest(http.MethodPost, "/v1/hearth/preferences", nil)
			r.AddCookie(&http.Cookie{Name: LoginCookieName, Value: tc.cookie})
			if tc.header != "" {
				r.Header.Set(accountHeader, tc.header)
			}
			w := httptest.NewRecorder()
			route.ServeHTTP(w, r)
			if w.Code != tc.want || reached != (tc.want == http.StatusNoContent) {
				t.Fatalf("got %d, reached %v; want %d", w.Code, reached, tc.want)
			}
		})
	}
}

// A page left open by one account must not sign the next one out.
func TestAnotherAccountsPageCannotSignOut(t *testing.T) {
	t.Parallel()
	s := NewServer(RESTConfig{RequireAuth: true, Users: []config.UserConfig{{ID: "alice"}, {ID: "bob"}}}, nil)
	if err := s.logins.put(&loginSession{ID: "bob-tab", UserID: "bob", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodDelete, "http://hob.example/v1/session", nil)
	r.AddCookie(&http.Cookie{Name: LoginCookieName, Value: "bob-tab"})
	r.Header.Set("Origin", "http://hob.example")
	r.Header.Set(accountHeader, "alice")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusPreconditionFailed || s.logins.get("bob-tab") == nil {
		t.Fatalf("got %d, signed in %v", w.Code, s.logins.get("bob-tab") != nil)
	}
}
