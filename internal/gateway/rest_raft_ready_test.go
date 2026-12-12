package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRESTReadyzRaft(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, status string
		bound, agent bool
		check        bool
		memberReady  bool
		code         int
	}{
		{name: "no check starting", status: "starting", code: http.StatusServiceUnavailable},
		{name: "no check no agent", status: "agent-not-configured", bound: true, code: http.StatusServiceUnavailable},
		{name: "starting", status: "starting", check: true, code: http.StatusServiceUnavailable},
		{name: "no agent", status: "agent-not-configured", bound: true, check: true, code: http.StatusServiceUnavailable},
		{name: "no check", status: "ready", bound: true, agent: true, code: http.StatusOK},
		{name: "ready", status: "ready", bound: true, agent: true, check: true, memberReady: true, code: http.StatusOK},
		{name: "not voter", status: "not-voter", bound: true, agent: true, check: true, code: http.StatusServiceUnavailable},
		{name: "no leader", status: "no-leader", bound: true, agent: true, check: true, code: http.StatusServiceUnavailable},
		{name: "catching up", status: "catching-up", bound: true, agent: true, check: true, code: http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewServer(RESTConfig{RequireAuth: true}, nil)
			s.ready = tc.bound
			if tc.agent {
				s.runner = &captureRunner{}
			}
			called := false
			if tc.check {
				s.SetMembershipReady(func() (bool, string) {
					called = true
					return tc.memberReady, tc.status
				})
			}
			mux := http.NewServeMux()
			s.registerRoutes(mux)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/readyz/raft", nil))
			if w.Code != tc.code {
				t.Fatalf("status = %d, want %d: %s", w.Code, tc.code, w.Body.String())
			}
			var body map[string]string
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if len(body) != 1 || body["status"] != tc.status {
				t.Fatalf("body = %v, want only status %q", body, tc.status)
			}
			if called != (tc.check && tc.bound && tc.agent) {
				t.Fatalf("membership check called = %v", called)
			}
			if tc.bound && tc.agent {
				for path, body := range map[string]string{"/healthz": `{"status":"ok"}`, "/readyz": `{"status":"ready"}`} {
					w := httptest.NewRecorder()
					mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
					if w.Code != http.StatusOK || w.Body.String() != body {
						t.Fatalf("%s changed: %d %s", path, w.Code, w.Body.String())
					}
				}
			}
		})
	}
}
