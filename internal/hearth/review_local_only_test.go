package hearth

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
)

func TestReviewLocalOnlyEscalationAndCreateRetry(t *testing.T) {
	for _, state := range []string{"working", "done", "failed", "cancelled", "denied"} {
		t.Run(state, func(t *testing.T) {
			dir := t.TempDir()
			outcome := Outcome{State: state, Text: "SECRET", LocalOnly: true}
			opts := Options{Read: func(context.Context, string, Job) (Outcome, error) { return outcome, nil }}
			s, err := Open(dir, opts)
			if err != nil {
				t.Fatal(err)
			}
			in := JobInput{Title: "Scan", Outcome: "Compare", Bot: "fern"}
			j, err := s.create(t.Context(), testOwner, "request", in)
			if err != nil {
				t.Fatal(err)
			}
			j.State = "working"
			addTestJob(t, s, testOwner, j)
			s.stepJob(t.Context(), testOwner, j)
			s, err = Open(dir, opts)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.ChatJob(testOwner, "fern", j.ID); !errors.Is(err, ErrLocalOnlyChat) {
				t.Errorf("escalated %s job exposed to chat: %v", state, err)
			}
			again, err := s.create(t.Context(), testOwner, "request", in)
			if err != nil || again.ID != j.ID {
				t.Errorf("unchanged create retry: %s, %v", again.ID, err)
			}
			if state == "working" {
				outcome.LocalOnly = false
				s.stepJob(t.Context(), testOwner, *s.state[testOwner].Jobs[j.ID])
				if _, err := s.ChatJob(testOwner, "fern", j.ID); !errors.Is(err, ErrLocalOnlyChat) {
					t.Fatal("escalation was removed")
				}
			}
			if state == "failed" || state == "cancelled" || state == "denied" {
				if err := s.jobAction(httptest.NewRequest("POST", "/", nil).WithContext(t.Context()), testOwner, j.ID, "retry"); err != nil {
					t.Fatal(err)
				}
				for _, next := range s.state[testOwner].Jobs {
					if next.Origin == "retry:"+j.ID {
						if _, err := s.ChatJob(testOwner, "fern", next.ID); !errors.Is(err, ErrLocalOnlyChat) {
							t.Fatal("retry lost escalation")
						}
					}
				}
			}
		})
	}
}
