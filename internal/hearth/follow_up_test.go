package hearth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	handoffBody = `"action":"handoff","version":1,"text":"Check the totals","bot":"pip"`
	reviseBody  = `"action":"revise","version":1,"text":"Add a next step","bot":""`
)

// addReport stores a two-version report with a private file.
func addReport(t *testing.T, s *Service) {
	t.Helper()
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Artifacts["report"] = &Artifact{
			ID: "report", Title: "Compare plans", Bot: "fern", Team: "hollow", Approved: 2,
			Versions: []Version{
				{Number: 1, Text: "First findings", Job: "job-1"},
				{Number: 2, Text: "Second findings", Job: "job-2", Base: 1, Date: time.Now().UTC(), LocalOnly: true, Files: []File{
					{Name: "plans.csv", Format: "csv", Size: 9, Blob: "blob-1"}, {Name: "plans.md", Format: "md", Size: 15},
				}},
			},
			Shares: map[string]int{"user:reviewer": 2, "user:other": 2},
		}
		w.Blobs = map[string][]byte{"blob-1": []byte("plan,cost")}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func startedJob(t *testing.T, body string) Job {
	t.Helper()
	var out struct {
		Saved bool
		Job   Job
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil || !out.Saved || out.Job.ID == "" || out.Job.Number == 0 {
		t.Fatalf("follow-up = %s, %v", body, err)
	}
	return out.Job
}

func TestRepeatedFollowUpReturnsTheFirstJob(t *testing.T) {
	for _, tc := range []struct{ name, body, from, to string }{
		{"handoff", handoffBody, "Check the totals", "Check the dates"},
		{"handoff to another hob", handoffBody, `"bot":"pip"`, `"bot":"bracken"`},
		{"handoff of another version", handoffBody, `"version":1`, `"version":2`},
		{"revise", reviseBody, "Add a next step", "Remove a step"},
		{"revise another version", reviseBody, `"version":1`, `"version":2`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			offDuty := false
			s, err := Open(t.TempDir(), Options{Sample: true, Validate: func(context.Context, string, JobInput) error {
				if offDuty {
					return errors.New("the selected hob is not available")
				}
				return nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			addReport(t, s)
			if !getSnapshot(t, s, testOwner).FollowsOnce {
				t.Fatal("the browser is not told that repeats are safe")
			}
			before := len(s.state[testOwner].Jobs)
			body := `{` + tc.body + `,"request":"request-1"}`
			code, first := postHearth(t, s, "artifacts/report", body)
			if code != http.StatusOK {
				t.Fatalf("follow-up = %d: %s", code, first)
			}
			offDuty = true
			code, again := postHearth(t, s, "artifacts/report", body)
			if code != http.StatusOK || startedJob(t, again).ID != startedJob(t, first).ID {
				t.Fatalf("retry = %d: %s", code, again)
			}
			if code, got := postHearth(t, s, "artifacts/report", strings.Replace(body, tc.from, tc.to, 1)); code != http.StatusConflict {
				t.Fatalf("other work = %d: %s, want a conflict", code, got)
			}
			if code, got := postHearth(t, s, "artifacts/report", strings.Replace(body, "request-1", strings.Repeat("r", 97), 1)); code != http.StatusBadRequest {
				t.Fatalf("long request = %d: %s", code, got)
			}
			if n := len(s.state[testOwner].Jobs); n != before+1 {
				t.Fatalf("%d jobs, want %d", n, before+1)
			}
		})
	}
}

func TestFollowUpsWithoutARequestStillStart(t *testing.T) {
	s, err := Open(t.TempDir(), Options{Sample: true})
	if err != nil {
		t.Fatal(err)
	}
	addReport(t, s)
	before := len(s.state[testOwner].Jobs)
	for range 2 {
		if code, got := postHearth(t, s, "artifacts/report", `{`+handoffBody+`}`); code != http.StatusOK {
			t.Fatalf("handoff = %d: %s", code, got)
		}
	}
	if n := len(s.state[testOwner].Jobs); n != before+2 {
		t.Fatalf("%d jobs, want %d", n, before+2)
	}
}

func TestFollowUpKeptWithoutAnAnswerIsNotRepeated(t *testing.T) {
	store := &lostAnswer{memWorkspaceStore: &memWorkspaceStore{records: map[string]WorkspaceRecord{}}}
	s, err := OpenReplicated(t.TempDir(), Options{Sample: true}, store)
	if err != nil {
		t.Fatal(err)
	}
	if code, got := postHearth(t, s, "preferences", `{"sound":true}`); code != http.StatusOK {
		t.Fatalf("setup = %d: %s", code, got)
	}
	addReport(t, s)
	before := len(s.state[testOwner].Jobs)
	store.lose = true
	body := `{` + handoffBody + `,"request":"request-1"}`
	if code, got := postHearth(t, s, "artifacts/report", body); code != http.StatusServiceUnavailable {
		t.Fatalf("lost answer = %d: %s, want it called unavailable, not refused", code, got)
	}
	code, got := postHearth(t, s, "artifacts/report", body)
	if code != http.StatusOK {
		t.Fatalf("retry = %d: %s", code, got)
	}
	startedJob(t, got)
	if n := len(s.state[testOwner].Jobs); n != before+1 {
		t.Fatalf("%d jobs, want %d", n, before+1)
	}
}

// Neither Start again nor clearing old jobs lets a request start twice.
func TestFollowUpRequestOutlivesItsJob(t *testing.T) {
	s, err := Open(t.TempDir(), Options{Sample: true})
	if err != nil {
		t.Fatal(err)
	}
	addReport(t, s)
	body := `{` + handoffBody + `,"request":"request-1"}`
	_, got := postHearth(t, s, "artifacts/report", body)
	first := startedJob(t, got)
	for _, action := range []string{"cancel", "retry"} {
		if code, got := postHearth(t, s, "jobs/"+first.ID, `{"action":"`+action+`"}`); code != http.StatusOK {
			t.Fatalf("%s = %d: %s", action, code, got)
		}
	}
	if _, got = postHearth(t, s, "artifacts/report", body); startedJob(t, got).ID != first.ID {
		t.Fatalf("retry answered with the copy: %s", got)
	}
	if err := s.edit(testOwner, func(w *workspace) error {
		for i := len(w.Jobs); i < jobLimit; i++ {
			id := newID()
			w.Jobs[id] = &Job{ID: id, State: "working", Created: time.Now().UTC()}
		}
		for _, j := range w.Jobs {
			if j.ID != first.ID {
				j.State = "working"
			}
		}
		return pruneJobs(w, time.Now().UTC())
	}); err != nil {
		t.Fatal(err)
	}
	if s.state[testOwner].Jobs[first.ID] != nil {
		t.Fatal("the job was not cleared away")
	}
	if code, got := postHearth(t, s, "artifacts/report", body); code != http.StatusConflict {
		t.Fatalf("repeat after clearing = %d: %s, want a conflict", code, got)
	}
}

func TestSharedReportCarriesOnlyWhatItsPageShows(t *testing.T) {
	s, err := Open(t.TempDir(), Options{Sample: true})
	if err != nil {
		t.Fatal(err)
	}
	addReport(t, s)
	get := func(who, path string) string {
		t.Helper()
		w := httptest.NewRecorder()
		s.Serve(w, httptest.NewRequest(http.MethodGet, "/v1/hearth/"+path, nil), who)
		if w.Code != http.StatusOK {
			t.Fatalf("%s = %d: %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	keys := func(m map[string]any) []string { return slices.Sorted(maps.Keys(m)) }
	owned := get(testOwner, "artifacts/report")
	var a map[string]any
	if err := json.Unmarshal([]byte(get("user:reviewer", "shared/report")), &a); err != nil {
		t.Fatal(err)
	}
	if got := keys(a); !slices.Equal(got, []string{"id", "title", "versions"}) {
		t.Fatalf("report carries %v", got)
	}
	versions := a["versions"].([]any)
	if len(versions) != 1 {
		t.Fatalf("%d versions, want only the shared one", len(versions))
	}
	v := versions[0].(map[string]any)
	if got := keys(v); !slices.Equal(got, []string{"files", "number", "text"}) || v["number"] != 2.0 || v["text"] != "Second findings" {
		t.Fatalf("version carries %v: %v", got, v)
	}
	want := []any{
		map[string]any{"name": "plans.csv", "format": "csv", "size": 9.0},
		map[string]any{"name": "plans.md", "format": "md", "size": 15.0},
	}
	if !reflect.DeepEqual(v["files"], want) {
		t.Fatalf("files = %v, want %v", v["files"], want)
	}
	for _, format := range []string{"csv", "md"} {
		if shared := get("user:reviewer", "shared/report/2/"+format); shared == "" || shared != get(testOwner, "artifacts/report/2/"+format) {
			t.Fatalf("shared %s = %q", format, shared)
		}
	}
	if after := get(testOwner, "artifacts/report"); after != owned || !strings.Contains(after, `"blob":"blob-1"`) || !strings.Contains(after, `"job":"job-2"`) {
		t.Fatalf("the owner's report changed: %s", after)
	}
}

func TestFollowUpIsKnownAfterAnOlderNodeSavesIt(t *testing.T) {
	for _, body := range []string{handoffBody, reviseBody} {
		s, err := Open(t.TempDir(), Options{Sample: true})
		if err != nil {
			t.Fatal(err)
		}
		addReport(t, s)
		_, got := postHearth(t, s, "artifacts/report", `{`+body+`,"request":"request-1"}`)
		first := startedJob(t, got)
		if err := s.edit(testOwner, func(w *workspace) error {
			j := w.Jobs[first.ID]
			// Everything a job held before follow-ups took requests.
			w.Jobs[first.ID] = &Job{
				JobInput: j.JobInput, ID: j.ID, Created: j.Created, Request: j.Request, Ended: j.Ended, State: j.State, Task: j.Task,
				Error: j.Error, Artifact: j.Artifact, Base: j.Base, Origin: j.Origin, OwnerWritten: j.OwnerWritten, Delivery: j.Delivery,
				Replies: j.Replies, Number: j.Number, WorkerLocalOnly: j.WorkerLocalOnly,
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if code, got := postHearth(t, s, "artifacts/report", `{`+body+`,"request":"request-1"}`); code != http.StatusOK || startedJob(t, got).ID != first.ID {
			t.Fatalf("repeat = %d: %s, want the first job", code, got)
		}
	}
}

func TestFollowUpIsNotRepeatedAfterAnOlderNodePrunesIt(t *testing.T) {
	s, err := Open(t.TempDir(), Options{Sample: true})
	if err != nil {
		t.Fatal(err)
	}
	addReport(t, s)
	body := `{` + handoffBody + `,"request":"request-1"}`
	_, got := postHearth(t, s, "artifacts/report", body)
	first := startedJob(t, got)
	change := func(fn func(*workspace)) {
		t.Helper()
		if err := s.edit(testOwner, func(w *workspace) error { fn(w); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	// Older nodes write no receipt when they prune a follow-up.
	change(func(w *workspace) { delete(w.Jobs, first.ID) })
	if code, got := postHearth(t, s, "artifacts/report", body); code != http.StatusConflict || !strings.Contains(got, first.ID) {
		t.Fatalf("repeat after pruning = %d: %s, want a conflict naming its job", code, got)
	}
	now := time.Now().UTC()
	change(func(w *workspace) { tidyReceipts(w, now) })
	if receipt := s.state[testOwner].JobReceipts["request-1"]; receipt.JobID != first.ID || !receipt.Expires.Equal(now.Add(jobReceiptTTL)) {
		t.Fatalf("receipt = %+v, want 30 days from when its job was missed", receipt)
	}
	change(func(w *workspace) { tidyReceipts(w, now.Add(jobReceiptTTL)) })
	if n := len(s.state[testOwner].JobReceipts); n != 0 {
		t.Fatalf("%d receipts outlived their 30 days", n)
	}
}

func TestFollowUpWaitsForRoomToRememberIt(t *testing.T) {
	dir := t.TempDir()
	open := func() *Service {
		t.Helper()
		s, err := Open(dir, Options{Sample: true})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	addReport(t, s)
	// As left by an older node that pruned as many follow-ups as fit.
	date := func(expires time.Time) {
		t.Helper()
		if err := s.edit(testOwner, func(w *workspace) error {
			for i := range jobReceiptLimit {
				id := fmt.Sprint("old-", i)
				keepReceipt(w, &Job{ID: id, Request: id}, expires)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	date(whileKept)
	body, jobs := `{`+handoffBody+`,"request":"request-1"}`, len(s.state[testOwner].Jobs)
	if code, got := postHearth(t, s, "artifacts/report", body); code == http.StatusOK || len(s.state[testOwner].Jobs) != jobs {
		t.Fatalf("follow-up with no room = %d: %s", code, got)
	}
	s = open()
	s.Tick(t.Context())
	s = open()
	for id, receipt := range s.state[testOwner].JobReceipts {
		if left := time.Until(receipt.Expires); left > jobReceiptTTL || left < jobReceiptTTL-time.Minute {
			t.Fatalf("receipt %s expires in %v, want 30 days", id, left)
		}
	}
	date(time.Now().Add(-time.Minute))
	_, got := postHearth(t, s, "artifacts/report", body)
	startedJob(t, got)
}

func TestPruningAFollowUpNeedsNoSecondReceipt(t *testing.T) {
	w, now := newWorkspace(), time.Now()
	for i := range jobLimit {
		id := fmt.Sprint("job-", i)
		w.Jobs[id] = &Job{ID: id, State: "working"}
	}
	done := w.Jobs["job-0"]
	done.State, done.Request, done.Origin = "delivered", "request-1", "handoff:report"
	keepReceipt(w, done, whileKept)
	for i := range jobReceiptLimit - 1 {
		keepReceipt(w, &Job{ID: newID(), Request: fmt.Sprint("old-", i)}, now.Add(jobReceiptTTL))
	}
	if err := pruneJobs(w, now); err != nil {
		t.Fatal(err)
	}
	if receipt := w.JobReceipts["request-1"]; w.Jobs["job-0"] != nil || !receipt.Expires.Equal(now.Add(jobReceiptTTL)) || len(w.JobReceipts) != jobReceiptLimit {
		t.Fatalf("receipt = %+v of %d, want its own one dated 30 days on", receipt, len(w.JobReceipts))
	}
}

func TestFollowUpRequestIsForOnePieceOfWork(t *testing.T) {
	for _, tc := range []struct{ name, first, path, second string }{
		{"another report", handoffBody, "artifacts/twin", handoffBody},
		{"another action", `"action":"handoff","version":1,"text":"Add a next step","bot":"fern"`, "artifacts/report", reviseBody},
		{"changes to another version saying the same", reviseBody, "artifacts/report", strings.Replace(reviseBody, `"version":1`, `"version":2`, 1)},
		{"a handoff of another version saying the same", handoffBody, "artifacts/report", strings.Replace(handoffBody, `"version":1`, `"version":2`, 1)},
		{"a new job", handoffBody, "jobs", `"title":"Follow-up: Compare plans","outcome":"Check the totals","bot":"pip","team":"hollow","context":"First findings","formats":null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Open(t.TempDir(), Options{Sample: true})
			if err != nil {
				t.Fatal(err)
			}
			addReport(t, s)
			if err := s.edit(testOwner, func(w *workspace) error {
				a := w.Artifacts["report"]
				a.Versions[1].Text, a.Versions[1].Files = a.Versions[0].Text, nil
				twin := *a
				twin.ID = "twin"
				w.Artifacts["twin"] = &twin
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			first := `{` + tc.first + `,"request":"request-1"}`
			_, got := postHearth(t, s, "artifacts/report", first)
			started := startedJob(t, got)
			jobs, revision := len(s.state[testOwner].Jobs), getSnapshot(t, s, testOwner).Revision
			if code, got := postHearth(t, s, tc.path, `{`+tc.second+`,"request":"request-1"}`); code != http.StatusConflict || !strings.Contains(got, "already started HOB-") {
				t.Fatalf("reused request = %d: %s, want a conflict naming its job", code, got)
			}
			if _, got := postHearth(t, s, "artifacts/report", first); startedJob(t, got).ID != started.ID {
				t.Fatalf("repeat = %s, want the first job", got)
			}
			if n := len(s.state[testOwner].Jobs); n != jobs {
				t.Fatalf("%d jobs, want %d", n, jobs)
			}
			if now := getSnapshot(t, s, testOwner).Revision; now != revision {
				t.Fatalf("a repeat was saved again: revision %d, want %d", now, revision)
			}
		})
	}
}
