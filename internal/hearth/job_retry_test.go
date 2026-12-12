package hearth

import (
	"context"
	"errors"
	"testing"
)

func TestRetriedJobRequestReturnsItsJobAfterTheHobGoesOffDuty(t *testing.T) {
	offDuty := false
	s, err := Open(t.TempDir(), Options{Validate: func(context.Context, string, JobInput) error {
		if offDuty {
			return errors.New("the selected hob is not available in this workshop")
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	in := JobInput{Bot: "fern", Title: "Report", Outcome: "Write it"}
	first, err := s.create(t.Context(), testOwner, "request-1", in)
	if err != nil {
		t.Fatal(err)
	}
	offDuty = true
	again, err := s.create(t.Context(), testOwner, "request-1", in)
	if err != nil || again.ID != first.ID {
		t.Fatalf("retry = %q, %v; want job %q", again.ID, err, first.ID)
	}
	if _, err := s.create(t.Context(), testOwner, "request-1", JobInput{Bot: "fern", Title: "Report", Outcome: "Write something else"}); !errors.Is(err, errConflict) {
		t.Fatalf("other work under the same request: %v, want a conflict", err)
	}
	if _, err := s.create(t.Context(), testOwner, "request-2", in); err == nil {
		t.Fatal("a new request was accepted while the hob was off duty")
	}
	if n := len(s.state[testOwner].Jobs); n != 1 {
		t.Fatalf("%d jobs, want 1", n)
	}
}
