package hearth

import (
	"context"
	"errors"
	"testing"
	"time"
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

// TestRetryPreservesOwnerWrittenFlag proves the retry path copies the owner-written
// classification instead of losing it. A console-created job keeps OwnerWritten
// across a retry; a job persisted before the flag existed (revise origin, no flag)
// stays not-owner-written after its retry, so classification keeps failing it
// closed to shared.
func TestRetryPreservesOwnerWrittenFlag(t *testing.T) {
	s, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	ownerJob, err := s.create(t.Context(), testOwner, "owner-req", JobInput{Bot: "fern", Title: "Report", Outcome: "Write it"})
	if err != nil {
		t.Fatal(err)
	}
	if !ownerJob.OwnerWritten {
		t.Fatal("console-created job should be owner-written")
	}
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Jobs[ownerJob.ID].State = "cancelled"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if code, body := postHearth(t, s, "jobs/"+ownerJob.ID, `{"action":"retry"}`); code != 200 {
		t.Fatalf("retry failed %d: %s", code, body)
	}
	retried := func(id string) Job {
		t.Helper()
		for _, j := range s.state[testOwner].Jobs {
			if j.Origin == "retry:"+id {
				return *j
			}
		}
		t.Fatalf("retried job for %s not found", id)
		return Job{}
	}
	if got := retried(ownerJob.ID); !got.OwnerWritten {
		t.Fatal("owner-written job lost its flag after retry")
	}

	// Simulate a job persisted before the OwnerWritten flag existed: no flag,
	// revise origin, no attached context, in a terminal state. Retrying it must
	// not invent the flag; classification must keep it shared.
	addTestJob(t, s, testOwner, Job{
		ID:      "legacy-job",
		Created: time.Now().UTC(),
		State:   "failed",
		Bot:     "fern",
		Title:   "Legacy",
		Outcome: "Task",
		Origin:  "revise:legacy-artifact",
	})
	if code, body := postHearth(t, s, "jobs/legacy-job", `{"action":"retry"}`); code != 200 {
		t.Fatalf("legacy retry failed %d: %s", code, body)
	}
	if got := retried("legacy-job"); got.OwnerWritten {
		t.Fatal("legacy job acquired owner-written flag on retry")
	}
}
