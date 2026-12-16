package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestConsoleJSONBodiesAreBounded(t *testing.T) {
	t.Parallel()
	srv := NewServer(RESTConfig{
		JWTValidator: webAuthValidator(t),
		Users:        enrolledAlice(),
		Bots:         stubBots{rec: &pb.BotRecord{Id: "worker", Owner: "user:alice"}},
		Groups:       stubGroups{rec: &pb.GroupRecord{Id: "team", Owner: "user:alice"}},
		Inbox:        captureTaskInbox{},
	}, &captureRunner{})
	token := mintJWTWith(t, "alice@idp", nil)
	for _, tc := range []struct {
		name    string
		method  string
		path    string
		handler http.HandlerFunc
		noAuth  bool
	}{
		{name: "create bot", method: http.MethodPost, path: "/v1/bots", handler: srv.handleBots},
		{name: "patch bot", method: http.MethodPatch, path: "/v1/bots/worker", handler: srv.handleBots},
		{name: "post inbox", method: http.MethodPost, path: "/v1/bots/worker/inbox", handler: srv.handleBots},
		{name: "patch inbox", method: http.MethodPatch, path: "/v1/inbox/worker/item", handler: srv.handleInboxItem},
		{name: "create group", method: http.MethodPost, path: "/v1/groups", handler: srv.handleGroups},
		{name: "patch group", method: http.MethodPatch, path: "/v1/groups/team", handler: srv.handleGroups},
		{name: "sign-in code", method: http.MethodPost, path: "/v1/session/code", handler: srv.handleSessionCode},
		{name: "sign-in without credentials", method: http.MethodPost, path: "/v1/session", handler: srv.handleSessionLogin, noAuth: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.Repeat(" ", int(consoleBodyLimit)) + `{"kind":"invalid"}`
			for _, length := range []int64{int64(len(body)), -1} {
				req := httptest.NewRequest(tc.method, tc.path,
					strings.NewReader(body))
				req.ContentLength = length
				if !tc.noAuth {
					req.Header.Set("Authorization", "Bearer "+token)
				}
				out := httptest.NewRecorder()
				tc.handler(out, req)
				if out.Code != http.StatusRequestEntityTooLarge {
					t.Errorf("content length %d: status = %d, want 413: %s", length, out.Code, out.Body.String())
				}
			}
		})
	}
	if len(srv.logins.codes) != 0 {
		t.Fatal("oversized request minted a sign-in code")
	}
}
