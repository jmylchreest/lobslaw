package hearth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMonitorBacklogSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	w := newWorkspace()
	s.state[testOwner] = w
	w.Monitors["m"] = &monitorRecord{ID: "m", Seen: "old", Field: "status", Investigation: "Investigate", Bot: "pip", Name: "Watch"}
	for i := range maxDeliveries {
		id := fmt.Sprint(i)
		w.Deliveries[id] = &Delivery{ID: id}
	}
	observe := func(value string, readErr error) {
		t.Helper()
		if _, err := s.recordObservation(testOwner, "m", s.state[testOwner].Monitors["m"], value, readErr); err != nil {
			t.Fatal(err)
		}
	}
	observe("new", nil)
	observe("new", nil)
	observe("", errors.New("offline"))
	observe("", errors.New("offline"))
	s, err = Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	pending := s.state[testOwner].PendingAlerts
	if len(pending) != 2 || !strings.Contains(pending[0].Text, "new") || pending[1].Text != "offline" {
		t.Fatalf("pending alerts: %+v", pending)
	}
	for i, d := range pending {
		archiveForAlert(t, s, fmt.Sprint(i))
		w = s.state[testOwner]
		if len(w.Deliveries) != maxDeliveries || w.Deliveries[d.ID] == nil || len(w.PendingAlerts) != 1-i || len(w.Jobs) != 1 {
			t.Fatalf("bad drain after archive %d", i)
		}
	}
}

type fixTransport struct {
	reads, writes int
	uncertain     bool
}

func (f *fixTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	value := "down"
	switch req.Method {
	case http.MethodGet:
		f.reads++
		if f.writes > 0 {
			value = "healthy"
		}
	case http.MethodPost:
		f.writes++
		if f.uncertain {
			return nil, errors.New("lost acknowledgement")
		}
	default:
		return nil, fmt.Errorf("unexpected method %s", req.Method)
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"status":"` + value + `"}`))}, nil
}

func fullMonitorInbox(t *testing.T, dir string, transport *fixTransport, pending int) (*Service, Options) {
	t.Helper()
	opts := Options{AllowedHosts: []string{"example.com"}, MonitorWrites: true, MonitorHTTP: &http.Client{Transport: transport},
		AuthorizeFix: func(context.Context, string, Monitor) error { return nil }}
	s := setupMonitor(t, dir, opts)
	if err := s.edit(testOwner, func(w *workspace) error {
		for i := range maxDeliveries {
			id := fmt.Sprint(i)
			w.Deliveries[id] = &Delivery{ID: id}
		}
		for i := range pending {
			addMonitorAlert(w, Delivery{ID: fmt.Sprintf("pending-%d", i)})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return s, opts
}

func archiveForAlert(t *testing.T, s *Service, id string) {
	t.Helper()
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"archived":true}`))
	if err := s.updateRecord(httptest.NewRecorder(), req, testOwner, "deliveries", id); err != nil {
		t.Fatal(err)
	}
}

func TestFullAlertBacklogStopsBeforeExternalAction(t *testing.T) {
	transport := &fixTransport{}
	s, _ := fullMonitorInbox(t, t.TempDir(), transport, maxDeliveries)
	check := func() error { return s.check(t.Context(), testOwner, "watch", true) }
	if err := check(); err == nil || err.Error() != alertsFull {
		t.Fatalf("check: %v", err)
	}
	if got := s.snapshot(testOwner).Monitors[0].Status; got != alertsFull {
		t.Fatalf("status: %q", got)
	}
	if transport.reads != 0 || transport.writes != 0 {
		t.Fatal("external request at capacity")
	}
	archiveForAlert(t, s, "0")
	if len(s.state[testOwner].PendingAlerts) != maxDeliveries-1 {
		t.Fatal("archive did not free one backlog slot")
	}
	if err := check(); err != nil {
		t.Fatal(err)
	}
	backlog := s.state[testOwner].PendingAlerts
	if transport.reads != 2 || transport.writes != 1 || len(backlog) != maxDeliveries || !strings.Contains(backlog[maxDeliveries-1].Text, "Fix verified") {
		t.Fatalf("last slot: %d queued, transport %+v", len(backlog), transport)
	}
	if err := check(); err == nil || err.Error() != alertsFull || transport.reads != 2 || transport.writes != 1 {
		t.Fatalf("check at refilled capacity: %v, %+v", err, transport)
	}
}

func TestMonitorFixReceiptSurvivesFullInbox(t *testing.T) {
	for _, tc := range []struct {
		status    string
		uncertain bool
	}{{"Fix verified", false}, {"Fix outcome uncertain", true}} {
		t.Run(tc.status, func(t *testing.T) {
			dir := t.TempDir()
			transport := &fixTransport{uncertain: tc.uncertain}
			s, opts := fullMonitorInbox(t, dir, transport, 0)
			if err := s.check(t.Context(), testOwner, "watch", true); err != nil {
				t.Fatal(err)
			}
			pending := s.state[testOwner].PendingAlerts
			if transport.writes != 1 || len(pending) != 1 || !strings.Contains(pending[0].Text, tc.status) {
				t.Fatalf("missing fix receipt: %+v", pending)
			}
			receipt := pending[0]
			reopened, err := Open(dir, opts)
			if err != nil {
				t.Fatal(err)
			}
			archiveForAlert(t, reopened, "0")
			if got := reopened.state[testOwner].Deliveries[receipt.ID]; got == nil || got.Text != receipt.Text || len(reopened.state[testOwner].PendingAlerts) != 0 {
				t.Fatal("first archive did not deliver the saved receipt")
			}
			if err := reopened.check(t.Context(), testOwner, "watch", true); err != nil {
				t.Fatal(err)
			}
			archiveForAlert(t, reopened, "1")
			w := reopened.state[testOwner]
			if got := w.Deliveries[receipt.ID]; got == nil || got.Text != receipt.Text || len(w.PendingAlerts) != 0 || transport.writes != 1 || w.Monitors["watch"].Paused != tc.uncertain {
				t.Fatalf("bad recovery: receipt %+v, pending %d, writes %d", got, len(w.PendingAlerts), transport.writes)
			}
			count := 0
			for _, d := range w.Deliveries {
				if d.Text == receipt.Text {
					count++
				}
			}
			if count != 1 {
				t.Fatalf("delivered %d copies", count)
			}
		})
	}
}
