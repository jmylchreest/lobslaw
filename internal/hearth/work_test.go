package hearth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestTickRetriesAndDeliversOnceAfterRestart(t *testing.T) {
	dir := t.TempDir()
	var submissions []string
	state := "working"
	opts := Options{
		Submit: func(_ context.Context, _ string, j Job) error {
			submissions = append(submissions, j.ID)
			if len(submissions) == 1 {
				return errors.New("try again")
			}
			return nil
		},
		Read: func(context.Context, string, Job) (Outcome, error) {
			return Outcome{State: state, Task: "task-1", Text: "Finished report"}, nil
		},
	}
	open := func() *Service {
		t.Helper()
		s, err := Open(dir, opts)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	j, err := s.create(t.Context(), testOwner, "request-1", JobInput{Bot: "fern", Title: "Report", Outcome: "Write it", Formats: []string{"md"}})
	if err != nil {
		t.Fatal(err)
	}
	s.Tick(t.Context())
	s = open()
	if record := s.state[testOwner].Jobs[j.ID]; record.State != "queued" || record.Error == "" {
		t.Fatalf("retry was not saved: %+v", record)
	}
	s.Tick(t.Context())
	s = open()
	if record := s.state[testOwner].Jobs[j.ID]; record.State != "working" || record.Task != "task-1" {
		t.Fatalf("admission was not saved: %+v", record)
	}
	working := s.state[testOwner]
	s.Tick(t.Context())
	if s.state[testOwner] != working {
		t.Fatal("unchanged worker output rewrote the workspace")
	}
	state = "done"
	s.Tick(t.Context())
	s = open()
	s.Tick(t.Context())
	w := s.state[testOwner]
	if len(submissions) != 2 || submissions[0] != j.ID || submissions[1] != j.ID {
		t.Fatalf("unexpected submissions: %v", submissions)
	}
	if w.Jobs[j.ID].State != "delivered" || len(w.Deliveries) != 1 || w.Deliveries[j.ID] == nil || len(w.Artifacts) != 1 || len(w.Artifacts[j.ID].Versions) != 1 {
		t.Fatalf("expected one durable report and receipt: %+v", w)
	}
}

func TestTickSkipsAnOverlappingSchedule(t *testing.T) {
	s, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Jobs["working"] = &Job{ID: "working", State: "working"}
		w.Schedules["due"] = &Schedule{ID: "due", Title: "Daily", Outcome: "Read the notes", Bot: "fern", Next: time.Now().Add(-time.Hour), Cadence: "daily", Time: "08:00", Timezone: "UTC", Last: "working"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s.Tick(t.Context())
	w := s.state[testOwner]
	a := w.Schedules["due"]
	if len(w.Jobs) != 1 || a.Last != "working" || !strings.Contains(a.Status, "still active") || !a.Next.After(time.Now()) {
		t.Fatalf("overlapping schedule was not skipped: %+v", a)
	}
}

func TestQueueReclaimsOldTerminalHistoryOnly(t *testing.T) {
	w := newWorkspace()
	w.Schedules["daily"] = &Schedule{Last: "job-000"}
	for i := range 200 {
		id := fmt.Sprintf("job-%03d", i)
		w.Jobs[id] = &Job{ID: id, State: "delivered", Created: time.Unix(int64(i), 0)}
	}
	w.Jobs["job-001"].State = "working"
	w.Artifacts["job-002"] = &Artifact{ID: "job-002"}
	w.Deliveries["job-002"] = &Delivery{ID: "job-002", Artifact: "job-002"}
	if err := queue(w, Job{ID: "new", State: "queued"}); err != nil {
		t.Fatal(err)
	}
	if len(w.Jobs) != 200 || w.Jobs["job-000"] == nil || w.Jobs["job-001"] == nil || w.Jobs["job-002"] != nil || w.Artifacts["job-002"] == nil || w.Deliveries["job-002"] == nil {
		t.Fatal("pruning did not preserve active work, the last scheduled run, reports and deliveries")
	}
}
