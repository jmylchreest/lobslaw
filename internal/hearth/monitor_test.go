package hearth

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testOwner = "user:alice"

type monitorTransport func(*http.Request) (*http.Response, error)

func (fn monitorTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func testMonitorOptions(t *testing.T, onWrite func() error) Options {
	t.Helper()
	return Options{AllowedHosts: []string{"example.com"}, MonitorWrites: true, MonitorHTTP: &http.Client{Transport: monitorTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "example.com" {
			t.Errorf("unexpected host: %s", r.URL.Host)
		}
		if r.Method == http.MethodPost {
			if err := onWrite(); err != nil {
				return nil, err
			}
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"status":"down"}`))}, nil
	})}}
}

func setupMonitor(t *testing.T, dir string, opts Options) *Service {
	t.Helper()
	s, err := Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Monitors["watch"] = &monitorRecord{ID: "watch", Name: "Source", Bot: "fern", URL: "https://example.com/status", Field: "status", Match: "down", FixURL: "https://example.com/fix", FixBody: "{}", Interval: 1}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestMonitorProductionWriteGuards(t *testing.T) {
	allow := func(context.Context, string, Monitor) error { return nil }
	for _, tc := range []struct {
		name      string
		authorize func(context.Context, string, Monitor) error
		disable   bool
		writes    int
		status    string
	}{
		{name: "absent authorizer", status: "blocked by policy"},
		{name: "denied authorizer", authorize: func(context.Context, string, Monitor) error { return errors.New("denied") }, status: "blocked by policy"},
		{name: "writes disabled on restart", authorize: allow, disable: true, status: "disabled on this deployment"},
		{name: "uncertain response", authorize: allow, writes: 1, status: "outcome uncertain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writes, dir := 0, t.TempDir()
			opts := testMonitorOptions(t, func() error { writes++; return errors.New("upstream disconnected") })
			opts.AuthorizeFix = tc.authorize
			s := setupMonitor(t, dir, opts)
			if tc.disable {
				opts.MonitorWrites = false
				var err error
				s, err = Open(dir, opts)
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := s.check(t.Context(), testOwner, "watch", true); err != nil {
				t.Fatal(err)
			}
			reopened, err := Open(dir, opts)
			if err != nil {
				t.Fatal(err)
			}
			m := reopened.state[testOwner].Monitors["watch"]
			if !m.Paused || !strings.Contains(m.Status, tc.status) {
				t.Fatalf("missing persisted safe pause: %+v", m.Monitor)
			}
			if err := reopened.check(t.Context(), testOwner, "watch", true); err != nil {
				t.Fatal(err)
			}
			if writes != tc.writes {
				t.Fatalf("sent %d POST requests, want %d", writes, tc.writes)
			}
		})
	}
}

func TestMonitorEditsAroundDispatch(t *testing.T) {
	for _, action := range []string{"pause", "delete", "delete while in flight"} {
		t.Run(action, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			inFlight := action == "delete while in flight"
			writes := 0
			opts := testMonitorOptions(t, func() error {
				writes++
				if inFlight {
					close(entered)
					<-release
				}
				return errors.New("upstream disconnected")
			})
			opts.AuthorizeFix = func(context.Context, string, Monitor) error {
				if !inFlight {
					close(entered)
					<-release
				}
				return nil
			}
			s := setupMonitor(t, t.TempDir(), opts)
			finished := make(chan error, 1)
			go func() { finished <- s.check(t.Context(), testOwner, "watch", true) }()
			<-entered
			verb := action
			if inFlight {
				verb = "delete"
			}
			w := httptest.NewRecorder()
			s.Serve(w, httptest.NewRequest(http.MethodPost, "/v1/hearth/monitors/watch", strings.NewReader(`{"action":"`+verb+`"}`)), testOwner)
			close(release)
			if err := <-finished; err != nil {
				t.Fatal(err)
			}
			if inFlight {
				if w.Code != http.StatusConflict || writes != 1 || len(s.snapshot(testOwner).Deliveries) != 1 {
					t.Fatalf("edit interfered with a dispatched fix: status=%d writes=%d", w.Code, writes)
				}
			} else if w.Code != http.StatusOK || writes != 0 {
				t.Fatalf("edit should prevent dispatch: status=%d writes=%d", w.Code, writes)
			}
		})
	}
}
