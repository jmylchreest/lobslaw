package hearth

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestJobsAreDatedWhenTheyEnd(t *testing.T) {
	s, err := Open(t.TempDir(), Options{Sample: true})
	if err != nil {
		t.Fatal(err)
	}
	s.state[testOwner] = newWorkspace()
	s.state[testOwner].Jobs["legacy"] = &Job{ID: "legacy", State: "failed"}
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Jobs["denied"] = &Job{ID: "denied", State: "waiting", Task: "sample"}
		w.Jobs["cancelled"] = &Job{ID: "cancelled", State: "queued"}
		w.Jobs["failed"] = &Job{ID: "failed", State: "working"}
		w.Jobs["delivered"] = &Job{ID: "delivered", State: "working"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	job := func(id string) Job {
		s.mu.Lock()
		defer s.mu.Unlock()
		return *s.state[testOwner].Jobs[id]
	}
	for _, id := range []string{"legacy", "denied", "cancelled", "failed", "delivered"} {
		if ended := job(id).Ended; !ended.IsZero() {
			t.Fatalf("%s is dated %v before it ended", id, ended)
		}
	}
	before := time.Now().UTC()
	for id, action := range map[string]string{"denied": "deny", "cancelled": "cancel"} {
		s.Serve(httptest.NewRecorder(), httptest.NewRequest("POST", "/v1/hearth/jobs/"+id, strings.NewReader(`{"action":"`+action+`"}`)), testOwner)
	}
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Jobs["failed"].State, w.Jobs["delivered"].State = "failed", "delivered"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"denied", "cancelled", "failed", "delivered"} {
		if ended := job(id).Ended; ended.Before(before) || ended.After(time.Now()) {
			t.Fatalf("%s ended at %v, want now", id, ended)
		}
	}

	ended := job("failed").Ended
	s.Serve(httptest.NewRecorder(), httptest.NewRequest("POST", "/v1/hearth/jobs/cancelled", strings.NewReader(`{"action":"cancel"}`)), testOwner)
	if err := s.edit(testOwner, func(w *workspace) error { w.Notes["fern"] = "later"; return nil }); err != nil {
		t.Fatal(err)
	}
	if got := job("failed").Ended; !got.Equal(ended) {
		t.Fatalf("a later edit moved the end from %v to %v", ended, got)
	}
	if got := job("legacy").Ended; !got.IsZero() {
		t.Fatalf("a job that ended before the field existed is dated %v", got)
	}
	if data, _ := json.Marshal(job("legacy")); strings.Contains(string(data), "ended") {
		t.Fatalf("an undated job saves an end time: %s", data)
	}
	if err := s.edit(testOwner, func(w *workspace) error { w.Jobs["failed"].State = "queued"; return nil }); err != nil {
		t.Fatal(err)
	}
	if got := job("failed").Ended; !got.IsZero() {
		t.Fatalf("a job running again still ended at %v", got)
	}
	_ = s.edit(testOwner, func(w *workspace) error { w.Jobs["failed"].State = "failed"; return errors.New("refused") })
	if got := job("failed"); got.State != "queued" || !got.Ended.IsZero() {
		t.Fatalf("a refused edit ended the job: %+v", got)
	}
}

func TestRetriedJobHasNoEndTime(t *testing.T) {
	s, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Jobs["old"] = &Job{Title: "Scan", Outcome: "Check", Bot: "fern", ID: "old", State: "failed"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRecorder()
	s.Serve(r, httptest.NewRequest("POST", "/v1/hearth/jobs/old", strings.NewReader(`{"action":"retry"}`)), testOwner)
	jobs := s.state[testOwner].Jobs
	if len(jobs) != 2 || jobs["old"].Ended.IsZero() {
		t.Fatalf("retry = %d with jobs %v", r.Code, jobs)
	}
	for id, j := range jobs {
		if id != "old" && !j.Ended.IsZero() {
			t.Fatalf("the retry is already dated %v", j.Ended)
		}
	}
}
