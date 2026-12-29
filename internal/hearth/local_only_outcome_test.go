package hearth

import (
	"context"
	"strings"
	"testing"
)

// TestChatJobSkipsLocalOnlyProgressStep checks that a progress step posted from a
// local-only turn never appears in chat; a plain step on the same task does.
func TestChatJobSkipsLocalOnlyProgressStep(t *testing.T) {
	s := chatJobService(t, Options{})
	err := s.edit(testOwner, func(w *workspace) error {
		w.Jobs["job-1"] = &Job{ID: "job-1", Title: "Scan", Outcome: "Compare vendors", Bot: "fern", State: "working", Task: "task-1"}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	secretStep := "SECRET local-only step"
	if err := s.PostProgress(t.Context(), testOwner, "fern", "team", "task-1", "", secretStep, nil, true); err != nil {
		t.Fatal(err)
	}
	// The local-only step is recorded with its flag.
	entries := s.progress[testOwner]
	var found bool
	for _, p := range entries {
		if p.Task == "task-1" && p.LocalOnly {
			found = true
		}
	}
	if !found {
		t.Fatalf("local-only progress step not recorded: %+v", entries)
	}
	got, err := s.ChatJob(testOwner, "fern", "job-1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, secretStep) {
		t.Fatalf("local-only progress step leaked into chat: %q", got)
	}
	// A plain step on the same task is then shown normally.
	if err := s.PostProgress(t.Context(), testOwner, "fern", "team", "task-1", "", "Comparing vendors", nil, false); err != nil {
		t.Fatal(err)
	}
	got, err = s.ChatJob(testOwner, "fern", "job-1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "Comparing vendors") {
		t.Fatalf("plain progress step missing from chat: %q", got)
	}
}

// TestPlainJobWithLocalOnlyOutcomeStampsVersionAndJob checks that when a plain job's
// worker result carries LocalOnly, the stamp lands on both the version and the job record.
func TestPlainJobWithLocalOnlyOutcomeStampsVersionAndJob(t *testing.T) {
	s := chatJobService(t, Options{
		Submit: func(_ context.Context, _ string, j Job) error { return nil },
		Read: func(_ context.Context, _ string, j Job) (Outcome, error) {
			return Outcome{State: "done", Text: "Sensitive report", LocalOnly: true}, nil
		},
	})
	err := s.edit(testOwner, func(w *workspace) error {
		w.Jobs["job-1"] = &Job{ID: "job-1", Title: "Scan", Outcome: "Compare vendors", Bot: "fern", State: "pending"}
		w.Artifacts["art-1"] = &Artifact{ID: "art-1", Title: "Scan", Bot: "fern"}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	job := s.state[testOwner].Jobs["job-1"]
	if job.LocalOnly {
		t.Fatal("job should start plain")
	}
	s.Tick(t.Context())
	w := s.state[testOwner]
	r := w.Jobs["job-1"]
	if r.State != "delivered" {
		t.Fatalf("job not delivered: %+v", r)
	}
	art := w.Artifacts[r.Artifact]
	if art == nil || len(art.Versions) == 0 {
		t.Fatalf("no version artifact for job %q (artifact=%q): %+v", job.ID, r.Artifact, r)
	}
	v := art.Versions[0]
	if !v.LocalOnly {
		t.Fatalf("version not stamped local-only: %+v", v)
	}
	if !r.IsLocalOnly() {
		t.Fatal("plain job not marked local-only when outcome carried LocalOnly")
	}
}

// TestChatJobOmitsLocalOnlyVersionExcerpt checks that a job that is not itself local-only
// but whose latest version is, does not leak that version's text into chat context.
func TestChatJobOmitsLocalOnlyVersionExcerpt(t *testing.T) {
	s := chatJobService(t, Options{})
	err := s.edit(testOwner, func(w *workspace) error {
		w.Jobs["job-1"] = &Job{ID: "job-1", Title: "Scan", Outcome: "Compare vendors", Bot: "fern", State: "working", Artifact: "art-1"}
		w.Artifacts["art-1"] = &Artifact{ID: "art-1", Title: "Scan", Bot: "fern", Versions: []Version{{Number: 1, Text: "SECRET", LocalOnly: true}}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.ChatJob(testOwner, "fern", "job-1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "SECRET") {
		t.Fatalf("local-only version leaked into chat: %q", got)
	}
}

// TestPostReminderCarriesLocalOnlyFlag checks that PostReminder accepts a localOnly
// argument and passes it to validateJob; when true, the gate sees LocalOnly=true.
func TestPostReminderCarriesLocalOnlyFlag(t *testing.T) {
	var gateSawLocalOnly bool
	s := chatJobService(t, Options{
		Validate: func(_ context.Context, _ string, in JobInput) error {
			if in.LocalOnly {
				gateSawLocalOnly = true
			}
			return nil
		},
	})
	if _, err := s.PostReminder(t.Context(), testOwner, "bot", "team", "id-local", "secret", true); err != nil {
		t.Fatalf("local-only reminder rejected: %v", err)
	}
	if !gateSawLocalOnly {
		t.Fatal("gate did not see LocalOnly=true for a local-only reminder")
	}
	gateSawLocalOnly = false
	if _, err := s.PostReminder(t.Context(), testOwner, "bot", "team", "id-plain", "hello", false); err != nil {
		t.Fatalf("plain reminder rejected: %v", err)
	}
	if gateSawLocalOnly {
		t.Fatal("gate saw LocalOnly=true for a plain reminder")
	}
}
