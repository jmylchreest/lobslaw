package hearth

import (
	"fmt"
	"maps"
	"testing"
	"time"
)

func jobNumbers(w *workspace) map[string]int {
	out := make(map[string]int, len(w.Jobs))
	for id, j := range w.Jobs {
		out[id] = j.Number
	}
	return out
}

func TestJobNumbersAreMonotonicAndSurviveRestart(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		j, err := s.create(t.Context(), testOwner, fmt.Sprintf("request-%d", i), JobInput{Bot: "fern", Title: "Report", Outcome: "Write it"})
		if err != nil {
			t.Fatal(err)
		}
		if j.Number != i+1 {
			t.Fatalf("job %d got number %d", i, j.Number)
		}
	}
	before := jobNumbers(s.state[testOwner])
	if s, err = Open(dir, Options{}); err != nil {
		t.Fatal(err)
	}
	if got := jobNumbers(s.state[testOwner]); !maps.Equal(got, before) {
		t.Fatalf("numbers changed on restart: %v, want %v", got, before)
	}
	next, err := s.create(t.Context(), testOwner, "request-after-restart", JobInput{Bot: "fern", Title: "Report", Outcome: "Write it"})
	if err != nil || next.Number != 4 {
		t.Fatalf("number after restart: %d, %v", next.Number, err)
	}
}

func TestJobNumbersSurviveAReplicatedReload(t *testing.T) {
	store := &memWorkspaceStore{records: map[string]WorkspaceRecord{}}
	s, err := OpenReplicated(t.TempDir(), Options{}, store)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if _, err := s.create(t.Context(), testOwner, fmt.Sprintf("request-%d", i), JobInput{Bot: "fern", Title: "Report", Outcome: "Write it"}); err != nil {
			t.Fatal(err)
		}
	}
	reloaded, err := OpenReplicated(t.TempDir(), Options{}, store)
	if err != nil {
		t.Fatal(err)
	}
	if err := reloaded.ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, want := jobNumbers(reloaded.state[testOwner]), jobNumbers(s.state[testOwner]); !maps.Equal(got, want) || reloaded.state[testOwner].JobNumber != 2 {
		t.Fatalf("reloaded numbers %v (counter %d), want %v", got, reloaded.state[testOwner].JobNumber, want)
	}
}

func TestJobNumbersAreNotReusedAfterPruning(t *testing.T) {
	s, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.edit(testOwner, func(w *workspace) error {
		for i := range jobLimit {
			if err := queue(w, Job{ID: fmt.Sprintf("old-%03d", i), State: "delivered", Created: time.Unix(int64(i), 0)}); err != nil {
				return err
			}
		}
		return queue(w, Job{ID: "new", State: "queued", Created: time.Now()})
	}); err != nil {
		t.Fatal(err)
	}
	w := s.state[testOwner]
	if w.Jobs["old-000"] != nil || w.Jobs["new"].Number != jobLimit+1 || w.JobNumber != jobLimit+1 {
		t.Fatalf("pruned workspace: oldest kept %v, new number %d, counter %d", w.Jobs["old-000"] != nil, w.Jobs["new"].Number, w.JobNumber)
	}
	seen := map[int]bool{}
	for _, j := range w.Jobs {
		if seen[j.Number] || j.Number < 1 {
			t.Fatalf("number %d reused or missing", j.Number)
		}
		seen[j.Number] = true
	}
}

// legacyJobs is a record saved before job numbers: one job already numbered and two unnumbered ones started at the same instant.
const legacyJobs = `{"jobs":{"b":{"id":"b","title":"B","outcome":"B","bot":"fern","team":"","formats":null,"context":"","created":"2026-12-09T08:00:00Z","state":"delivered"},"a":{"id":"a","title":"A","outcome":"A","bot":"fern","team":"","formats":null,"context":"","created":"2026-12-09T08:00:00Z","state":"delivered"},"c":{"id":"c","title":"C","outcome":"C","bot":"fern","team":"","formats":null,"context":"","created":"2026-12-09T07:00:00Z","state":"delivered"},"n":{"id":"n","title":"N","outcome":"N","bot":"fern","team":"","formats":null,"context":"","created":"2026-12-09T09:00:00Z","state":"queued","number":7}},"artifacts":{},"deliveries":{},"schedules":{},"monitors":{},"notes":{},"prefs":{"timezone":"UTC"},"sample":"healthy"}`

func TestJobNumberBackfillIsDeterministic(t *testing.T) {
	want := map[string]int{"c": 8, "a": 9, "b": 10, "n": 7}
	for replica := range 3 {
		store := &memWorkspaceStore{records: map[string]WorkspaceRecord{testOwner: {Revision: 1, Data: []byte(legacyJobs)}}}
		s, err := OpenReplicated(t.TempDir(), Options{}, store)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.ready(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := jobNumbers(s.state[testOwner]); !maps.Equal(got, want) {
			t.Fatalf("replica %d backfilled %v, want %v", replica, got, want)
		}
		next, err := s.create(t.Context(), testOwner, "after-backfill", JobInput{Bot: "fern", Title: "Report", Outcome: "Write it"})
		if err != nil || next.Number != 11 {
			t.Fatalf("replica %d next number %d, %v", replica, next.Number, err)
		}
	}
}
