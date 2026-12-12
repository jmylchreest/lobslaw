package hearth

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
)

func TestCancelAfterLostAdmissionAcknowledgement(t *testing.T) {
	dir := t.TempDir()
	var posted, cancelled string
	opts := Options{
		Submit: func(_ context.Context, _ string, j Job) error {
			posted = j.ID
			return errors.New("acknowledgement lost")
		},
		Cancel: func(_ context.Context, _ string, j Job) error { cancelled = j.ID; return nil },
		Read:   func(context.Context, string, Job) (Outcome, error) { return Outcome{State: "cancelled"}, nil },
	}
	s, err := Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	j, err := s.create(t.Context(), testOwner, "request", JobInput{Title: "Check", Outcome: "Report status", Bot: "fern"})
	if err != nil {
		t.Fatal(err)
	}
	s.Tick(t.Context())
	s, err = Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/", nil)
	if err := s.jobAction(req, testOwner, j.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	if posted != j.ID || cancelled != posted || terminal(s.state[testOwner].Jobs[j.ID].State) {
		t.Fatal("cancellation did not await worker confirmation")
	}
	s.Tick(t.Context())
	if got := s.state[testOwner].Jobs[j.ID].State; got != "cancelled" {
		t.Fatalf("state = %s", got)
	}
}
