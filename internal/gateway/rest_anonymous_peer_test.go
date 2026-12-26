package gateway

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	jwtlib "github.com/golang-jwt/jwt/v5"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

// Anonymous access is loopback-only unless opted in; a valid token works from anywhere.
func TestAnonymousPeerGate(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		remote      string
		headers     map[string]string
		validator   bool
		allowRemote bool
		token       bool
		wantUser    string // empty means the request must be refused
	}{
		{name: "ipv4_loopback_admits", remote: "127.0.0.1:5000", wantUser: types.AnonymousUserID},
		{name: "ipv6_loopback_admits", remote: "[::1]:5000", wantUser: types.AnonymousUserID},
		{name: "remote_peer_refused", remote: "192.168.1.20:5000"},
		{name: "unparsable_peer_refused", remote: "garbage"},
		{name: "spoofed_forwarded_for_ignored", remote: "192.168.1.20:5000",
			headers: map[string]string{"X-Forwarded-For": "127.0.0.1"}},
		{name: "opt_in_allows_remote", remote: "192.168.1.20:5000", allowRemote: true,
			wantUser: types.AnonymousUserID},
		{name: "missing_token_with_validator_refused", remote: "192.168.1.20:5000", validator: true},
		{name: "valid_token_admitted_from_remote", remote: "192.168.1.20:5000", validator: true,
			token: true, wantUser: "alice"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := RESTConfig{DefaultScope: "public", AllowRemoteAnonymous: tc.allowRemote}
			if tc.validator {
				cfg.JWTValidator = webAuthValidator(t)
			}
			srv := NewServer(cfg, nil)
			r := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			r.RemoteAddr = tc.remote
			for k, v := range tc.headers {
				r.Header.Set(k, v)
			}
			if tc.token {
				r.Header.Set("Authorization", "Bearer "+mintJWTWith(t, "alice", nil))
			}
			claims, err := srv.authenticate(r, false)
			if tc.wantUser == "" {
				if !errors.Is(err, ErrRemoteAnonymous) {
					t.Fatalf("remote=%s: err=%v, want ErrRemoteAnonymous", tc.remote, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("remote=%s: unexpected error: %v", tc.remote, err)
			}
			if claims == nil || claims.UserID != tc.wantUser {
				t.Fatalf("remote=%s: claims=%v, want UserID %q", tc.remote, claims, tc.wantUser)
			}
		})
	}
}

// A remote anonymous POST /v1/messages gets 401 with the fixed message and never the peer address.
func TestAnonymousPeerRemoteRefused(t *testing.T) {
	t.Parallel()
	srv := NewServer(RESTConfig{DefaultScope: "public"}, &captureRunner{})
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"message":"write"}`))
	// httptest.NewRequest defaults RemoteAddr to 192.0.2.1:1234 — a remote peer.
	srv.handleMessages(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, ErrRemoteAnonymous.Error()) {
		t.Fatalf("body missing the fixed refusal message: %s", body)
	}
	if strings.Contains(body, "192.0.2.1") {
		t.Fatalf("peer address leaked into the response: %s", body)
	}
}

func TestRESTBlankScopeRequiresAuthentication(t *testing.T) {
	t.Parallel()
	for _, scope := range []string{"", " \t\n"} {
		for _, remote := range []string{"127.0.0.1:5000", "[::1]:5000", "192.168.1.20:5000"} {
			for _, allowRemote := range []bool{false, true} {
				for _, validator := range []bool{false, true} {
					cfg := RESTConfig{DefaultScope: scope, AllowRemoteAnonymous: allowRemote}
					if validator {
						cfg.JWTValidator = webAuthValidator(t)
					}
					runner := &captureRunner{}
					srv := NewServer(cfg, runner)
					for _, token := range []string{"", "Bearer invalid"} {
						r := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"message":"hello"}`))
						r.RemoteAddr = remote
						r.Header.Set("Authorization", token)
						w := httptest.NewRecorder()
						srv.handleMessages(w, r)
						if validator && token != "" && w.Body.String() != "{\"error\":\"token validation failed\"}\n" {
							t.Errorf("token validation details reached the response: %s", w.Body.String())
						}
						if w.Code != http.StatusUnauthorized || runner.lastRequest().Message != "" {
							t.Errorf("scope=%q remote=%s allowRemote=%v validator=%v token=%q: status=%d; turn=%q", scope, remote, allowRemote, validator, token, w.Code, runner.lastRequest().Message)
						}
					}
					if validator {
						r := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"message":"hello"}`))
						r.RemoteAddr = remote
						r.Header.Set("Authorization", "Bearer "+mintJWTWith(t, "alice", nil))
						w := httptest.NewRecorder()
						srv.handleMessages(w, r)
						if w.Code != http.StatusOK || runner.lastRequest().Claims.UserID != "alice" {
							t.Errorf("valid token refused: status=%d body=%s", w.Code, w.Body.String())
						}
					}
				}
			}
		}
	}
}

func TestAnonymousRESTScopeLeavesSignedInScope(t *testing.T) {
	t.Parallel()
	runner := &captureRunner{}
	srv := startWebREST(t, runner, func(cfg *RESTConfig) {
		cfg.RequireAuth = false
		cfg.DefaultScope = "family"
		cfg.AnonymousScope = "public"
	})
	base := webBaseURL(srv)
	send := func(h http.Header) string {
		t.Helper()
		resp := doJSON(t, http.MethodPost, base+"/v1/messages", `{"message":"hi"}`, h)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("messages: %d", resp.StatusCode)
		}
		return runner.lastRequest().Claims.Scope
	}
	if got := send(nil); got != "public" {
		t.Fatalf("anonymous scope=%q want public", got)
	}
	if got := send(http.Header{"Authorization": []string{"Bearer " + mintJWTWith(t, "alice@idp", jwtlib.MapClaims{"scope": "owner"})}}); got != "owner" {
		t.Fatalf("scoped token scope=%q want owner", got)
	}
	unscoped := mintJWTWith(t, "alice@idp", jwtlib.MapClaims{"scope": nil})
	if got := send(http.Header{"Authorization": []string{"Bearer " + unscoped}}); got != "family" {
		t.Fatalf("unscoped token scope=%q want family", got)
	}
	login := doJSON(t, http.MethodPost, base+"/v1/session", "", http.Header{"Authorization": []string{"Bearer " + unscoped}})
	cookie := loginCookie(login)
	if cookie == nil {
		t.Fatal("missing login cookie")
	}
	if got := send(cookieHeader(cookie, originFor(base))); got != "family" {
		t.Fatalf("unscoped session scope=%q want family", got)
	}
}
