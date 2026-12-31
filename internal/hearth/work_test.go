package hearth

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http/httptest"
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

func TestLocalOnlyJobSurvivesRestartAndRetry(t *testing.T) {
	dir := t.TempDir()
	var submissions []string
	opts := Options{
		Submit: func(_ context.Context, _ string, j Job) error {
			submissions = append(submissions, j.ID)
			return fmt.Errorf("attempt %d", len(submissions))
		},
		Read: func(context.Context, string, Job) (Outcome, error) {
			return Outcome{State: "done", Task: "task-1", Text: "Report"}, nil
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

	// Create a local-only job.
	s := open()
	input := JobInput{Bot: "fern", Title: "Sensitive", Outcome: "Local analysis", LocalOnly: true}
	job, err := s.create(t.Context(), testOwner, "req-local", input)
	if err != nil {
		t.Fatal(err)
	}
	if !job.LocalOnly {
		t.Fatal("expected job to be local-only")
	}

	// Restart and verify LocalOnly survives.
	s = open()
	if record := s.state[testOwner].Jobs[job.ID]; record.LocalOnly != true {
		t.Fatalf("LocalOnly not preserved after restart: %+v", record)
	}

	// Retry the job and verify it is still local-only. The job must be in a
	// terminal state (cancelled, failed, denied) to be retried; simulate failure first.
	if err := s.edit(testOwner, func(w *workspace) error {
		if j := w.Jobs[job.ID]; j != nil {
			j.State = "failed"
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	code, _ := postHearth(t, s, "jobs/"+job.ID, `{"action":"retry"}`)
	if code != 200 {
		t.Fatalf("retry failed with code %d", code)
	}
	s = open()
	// Find the retried job by checking for a job with LocalOnly set.
	for _, j := range s.state[testOwner].Jobs {
		if j.Origin == "retry:"+job.ID {
			if !j.LocalOnly {
				t.Fatal("LocalOnly not preserved on retry")
			}
			return
		}
	}
	t.Fatal("retried job not found")
}

func TestRevisePreservesLocalOnly(t *testing.T) {
	dir := t.TempDir()
	var submissions []string
	opts := Options{
		Submit: func(_ context.Context, _ string, j Job) error {
			submissions = append(submissions, j.ID)
			return nil
		},
		Read: func(context.Context, string, Job) (Outcome, error) {
			return Outcome{State: "done", Task: "task-1", Text: "Local report"}, nil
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
	input := JobInput{Bot: "fern", Title: "Local analysis", Outcome: "Sensitive output", LocalOnly: true}
	job, err := s.create(t.Context(), testOwner, "req-local", input)
	if err != nil {
		t.Fatal(err)
	}

	// Tick until delivered (artifact version created with Job reference).
	for range 5 {
		s.Tick(t.Context())
	}
	s = open()
	w := s.state[testOwner]
	if w.Jobs[job.ID].State != "delivered" {
		t.Fatalf("job not delivered: %+v", w.Jobs[job.ID])
	}
	artifactID := w.Jobs[job.ID].Artifact
	if artifactID == "" {
		t.Fatal("no artifact created")
	}
	a := w.Artifacts[artifactID]
	if len(a.Versions) == 0 {
		t.Fatal("no versions on artifact")
	}
	if a.Versions[0].Job != job.ID {
		t.Fatalf("version job id mismatch: got %q, want %q", a.Versions[0].Job, job.ID)
	}
	if !a.Versions[0].LocalOnly {
		t.Fatal("version should have LocalOnly=true when produced by a local-only job")
	}

	// Revise the artifact with a local-only producer; expect the new job to keep LocalOnly.
	_, err = s.changeArtifact(httptest.NewRequest("POST", "/", nil), testOwner, artifactID, artifactAction{Action: "revise", Version: 1, Text: "Refine the analysis"})
	if err != nil {
		t.Fatalf("revise failed: %v", err)
	}
	s = open()
	w = s.state[testOwner]
	foundRevise := false
	for _, j := range w.Jobs {
		if j.Origin == "revise:"+artifactID {
			foundRevise = true
			if !j.LocalOnly {
				t.Fatal("revise did not preserve LocalOnly")
			}
			if j.Title != a.Title {
				t.Fatalf("revise title mismatch: got %q, want %q", j.Title, a.Title)
			}
		}
	}
	if !foundRevise {
		t.Fatal("revise job not found")
	}

	// Handoff to another bot; LocalOnly must still propagate.
	_, err = s.changeArtifact(httptest.NewRequest("POST", "/", nil), testOwner, artifactID, artifactAction{Action: "handoff", Version: 1, Text: "Handoff text", Bot: "pip"})
	if err != nil {
		t.Fatalf("handoff failed: %v", err)
	}
	s = open()
	w = s.state[testOwner]
	foundHandoff := false
	for _, j := range w.Jobs {
		if j.Origin == "handoff:"+artifactID {
			foundHandoff = true
			if !j.LocalOnly {
				t.Fatal("handoff did not preserve LocalOnly")
			}
			if j.Bot != "pip" {
				t.Fatalf("handoff bot mismatch: got %q, want pip", j.Bot)
			}
		}
	}
	if !foundHandoff {
		t.Fatal("handoff job not found")
	}
}

func TestReviseHandoffWithPrunedProducer(t *testing.T) {
	dir := t.TempDir()
	opts := Options{
		Submit: func(_ context.Context, _ string, j Job) error { return nil },
		Read:   func(context.Context, string, Job) (Outcome, error) { return Outcome{State: "done"}, nil },
	}
	open := func() *Service {
		t.Helper()
		srv, err := Open(dir, opts)
		if err != nil {
			t.Fatal(err)
		}
		return srv
	}

	var err error
	s := open()
	err = s.edit(testOwner, func(w *workspace) error {
		w.Artifacts["orphan"] = &Artifact{
			ID:       "orphan",
			Title:    "Orphan artifact",
			Bot:      "fern",
			Team:     "team-1",
			Versions: []Version{{Number: 1, Text: "Some text", Job: "pruned-producer-id"}},
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.changeArtifact(httptest.NewRequest("POST", "/", nil), testOwner, "orphan", artifactAction{Action: "revise", Version: 1, Text: "Try to revise"})
	if err != nil {
		t.Fatalf("revise should succeed even when producer job is pruned, got error: %v", err)
	}
	s = open()
	w := s.state[testOwner]
	foundRevise := false
	for _, j := range w.Jobs {
		if j.Origin == "revise:orphan" {
			foundRevise = true
			if j.LocalOnly {
				t.Fatal("revise job should not be local-only when version has no LocalOnly flag")
			}
			if j.Title != "Orphan artifact" {
				t.Fatalf("revise title mismatch: got %q, want %q", j.Title, "Orphan artifact")
			}
		}
	}
	if !foundRevise {
		t.Fatal("revise job not found")
	}

	_, err = s.changeArtifact(httptest.NewRequest("POST", "/", nil), testOwner, "orphan", artifactAction{Action: "handoff", Version: 1, Text: "Handoff text", Bot: "pip"})
	if err != nil {
		t.Fatalf("handoff should succeed even when producer job is pruned, got error: %v", err)
	}
	s = open()
	w = s.state[testOwner]
	foundHandoff := false
	for _, j := range w.Jobs {
		if j.Origin == "handoff:orphan" {
			foundHandoff = true
			if j.LocalOnly {
				t.Fatal("handoff job should not be local-only when version has no LocalOnly flag")
			}
			if j.Title != "Follow-up: Orphan artifact" {
				t.Fatalf("handoff title mismatch: got %q, want %q", j.Title, "Follow-up: Orphan artifact")
			}
		}
	}
	if !foundHandoff {
		t.Fatal("handoff job not found")
	}
}

func TestRevisePreservesLocalOnlyAfterProducerDeleted(t *testing.T) {
	dir := t.TempDir()
	var submissions []string
	opts := Options{
		Submit: func(_ context.Context, _ string, j Job) error {
			submissions = append(submissions, j.ID)
			return nil
		},
		Read: func(context.Context, string, Job) (Outcome, error) {
			return Outcome{State: "done", Task: "task-1", Text: "Local report"}, nil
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
	input := JobInput{Bot: "fern", Title: "Local analysis", Outcome: "Sensitive output", LocalOnly: true}
	job, err := s.create(t.Context(), testOwner, "req-local", input)
	if err != nil {
		t.Fatal(err)
	}

	for range 5 {
		s.Tick(t.Context())
	}
	s = open()
	w := s.state[testOwner]
	artifactID := w.Jobs[job.ID].Artifact
	if artifactID == "" {
		t.Fatal("no artifact created")
	}

	err = s.edit(testOwner, func(w *workspace) error {
		delete(w.Jobs, job.ID)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = s.changeArtifact(httptest.NewRequest("POST", "/", nil), testOwner, artifactID, artifactAction{Action: "revise", Version: 1, Text: "Refine the analysis"})
	if err != nil {
		t.Fatalf("revise should succeed after producer job is pruned: %v", err)
	}
	s = open()
	w = s.state[testOwner]
	foundRevise := false
	for _, j := range w.Jobs {
		if j.Origin == "revise:"+artifactID {
			foundRevise = true
			if !j.LocalOnly {
				t.Fatal("revise after producer deleted should still be LocalOnly from version")
			}
		}
	}
	if !foundRevise {
		t.Fatal("revise job not found")
	}

	_, err = s.changeArtifact(httptest.NewRequest("POST", "/", nil), testOwner, artifactID, artifactAction{Action: "handoff", Version: 1, Text: "Handoff text", Bot: "pip"})
	if err != nil {
		t.Fatalf("handoff should succeed after producer job is pruned: %v", err)
	}
	s = open()
	w = s.state[testOwner]
	foundHandoff := false
	for _, j := range w.Jobs {
		if j.Origin == "handoff:"+artifactID {
			foundHandoff = true
			if !j.LocalOnly {
				t.Fatal("handoff after producer deleted should still be LocalOnly from version")
			}
			if j.Bot != "pip" {
				t.Fatalf("handoff bot mismatch: got %q, want pip", j.Bot)
			}
		}
	}
	if !foundHandoff {
		t.Fatal("handoff job not found")
	}
}

func TestTickSkipsAnOverlappingSchedule(t *testing.T) {
	s, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Jobs["working"] = &Job{ID: "working", State: "working"}
		w.Schedules["due"] = &Schedule{ID: "due", Title: "Daily", Outcome: "Read the notes", Bot: "fern", Next: time.Now().Add(-time.Hour), Cadence: CadenceDaily, Time: "08:00", Timezone: "UTC", Last: "working"}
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

// Files treats a report with no delivery left as archived.
func TestFullInboxClearsOnlyArchivedDeliveries(t *testing.T) {
	s, err := Open(t.TempDir(), SampleOptions())
	if err != nil {
		t.Fatal(err)
	}
	const owner = "user:james"
	post := func(turn string) (string, error) {
		return s.PostDelivery(t.Context(), owner, "fern", "hollow", turn, "", "Report", "Ready", "report.md", base64.StdEncoding.EncodeToString([]byte("done")), false)
	}
	archived, err := post("archived")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.edit(owner, func(w *workspace) error {
		for _, d := range w.Deliveries {
			d.Archived = d.ID == archived
		}
		for i := len(w.Deliveries); i < maxDeliveries; i++ {
			id := fmt.Sprintf("kept-%03d", i)
			w.Deliveries[id] = &Delivery{ID: id}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	latest, err := post("latest")
	if err != nil {
		t.Fatal(err)
	}
	w := s.state[owner]
	if w.Deliveries[archived] != nil || w.Artifacts[archived] == nil || w.Deliveries[latest] == nil {
		t.Fatal("a full inbox must clear the archived delivery and keep its report")
	}
	reports := len(w.Artifacts)
	if _, err := post("refused"); err == nil {
		t.Fatal("a full inbox with nothing archived must refuse new work")
	}
	if w := s.state[owner]; len(w.Artifacts) != reports || len(w.Deliveries) != maxDeliveries {
		t.Fatal("refused work must leave no report behind")
	}
}

func TestPrunedJobRequestSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	open := func() *Service {
		t.Helper()
		s, err := Open(dir, Options{})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	input := JobInput{Bot: "fern", Title: "Report", Outcome: "Write it"}
	job, err := s.create(t.Context(), testOwner, "original-request", input)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Jobs[job.ID].State = "delivered"
		for i := 1; i < jobLimit; i++ {
			id := fmt.Sprintf("job-%03d", i)
			w.Jobs[id] = &Job{ID: id, State: "working"}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.create(t.Context(), testOwner, "new-request", input); err != nil {
		t.Fatal(err)
	}
	s = open()
	w := s.state[testOwner]
	receipt := w.JobReceipts["original-request"]
	if w.Jobs[job.ID] != nil || receipt.JobID != job.ID || !receipt.Expires.After(time.Now().Add(29*24*time.Hour)) {
		t.Fatalf("expected a durable receipt for the pruned job: %+v", receipt)
	}
	if _, err := s.create(t.Context(), testOwner, "original-request", input); !errors.Is(err, errConflict) || !strings.Contains(err.Error(), job.ID) {
		t.Fatalf("expected replay to identify the original job, got %v", err)
	}
}

func TestPruningDoesNotEvictUnexpiredReceiptsAtCapacity(t *testing.T) {
	for _, origin := range []string{"", "handoff:report", "revise:report"} {
		t.Run(origin, func(t *testing.T) { testPruningAtCapacity(t, origin) })
	}
}

func testPruningAtCapacity(t *testing.T, origin string) {
	t.Helper()
	w := newWorkspace()
	now := time.Now()
	w.JobReceipts = make(map[string]jobReceipt)
	for i := range jobReceiptLimit {
		id := fmt.Sprint(i)
		w.JobReceipts[id] = jobReceipt{JobID: id, Expires: now.Add(jobReceiptTTL)}
	}
	for i := range jobLimit {
		id := fmt.Sprintf("job-%03d", i)
		w.Jobs[id] = &Job{ID: id, State: "working"}
	}
	prior := w.Jobs["job-000"]
	prior.State, prior.Request, prior.Origin = "delivered", "old-request", origin
	if err := pruneJobs(w, now); err == nil || w.Jobs[prior.ID] == nil || len(w.JobReceipts) != jobReceiptLimit {
		t.Fatal("pruning dropped a request while all receipt slots were protected")
	}
	if err := pruneJobs(w, now.Add(jobReceiptTTL)); err != nil || w.Jobs[prior.ID] != nil || len(w.JobReceipts) != 1 || w.JobReceipts[prior.Request].JobID != prior.ID {
		t.Fatalf("expired receipts did not free space for safe pruning: %v", err)
	}
}
