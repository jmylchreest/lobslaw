package hearth

import (
	"errors"
	"fmt"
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
		req := httptest.NewRequest("POST", "/", strings.NewReader(`{"archived":true}`))
		if err := s.updateRecord(httptest.NewRecorder(), req, testOwner, "deliveries", fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
		w = s.state[testOwner]
		if len(w.Deliveries) != maxDeliveries || w.Deliveries[d.ID] == nil || len(w.PendingAlerts) != 1-i || len(w.Jobs) != 1 {
			t.Fatalf("bad drain after archive %d", i)
		}
	}
}

func TestFullAlertBacklogStopsBeforeExternalAction(t *testing.T) {
	s := setupMonitor(t, t.TempDir(), Options{})
	w := s.state[testOwner]
	w.PendingAlerts = make([]Delivery, maxDeliveries)
	if err := s.check(t.Context(), testOwner, "watch", true); err == nil || err.Error() != alertsFull {
		t.Fatalf("check: %v", err)
	}
	if got := s.snapshot(testOwner).Monitors[0].Status; got != alertsFull {
		t.Fatalf("status: %q", got)
	}
}
