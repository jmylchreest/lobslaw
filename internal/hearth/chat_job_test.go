package hearth

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func chatJobService(t *testing.T, opts Options) *Service {
	t.Helper()
	s, err := Open(t.TempDir(), opts)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func addTestJob(t *testing.T, s *Service, owner string, j Job) {
	t.Helper()
	if err := s.edit(owner, func(w *workspace) error { w.Jobs[j.ID] = &j; return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestChatJobRefusesLocalOnlyJobs(t *testing.T) {
	s := chatJobService(t, Options{})
	addTestJob(t, s, testOwner, Job{ID: "job-local", Title: "Private scan", Outcome: "Compare three vendors", Bot: "fern", State: "working", LocalOnly: true})
	addTestJob(t, s, testOwner, Job{ID: "job-shared", Title: "Public scan", Outcome: "Compare three vendors", Bot: "fern", State: "working"})

	if _, err := s.ChatJob(testOwner, "fern", "job-local"); !errors.Is(err, ErrLocalOnlyChat) {
		t.Fatalf("local-only job did not refuse chat: %v", err)
	}
	if _, err := s.ChatJob(testOwner, "fern", "job-shared"); err != nil {
		t.Fatalf("shared job was refused: %v", err)
	}
}

func TestChatJobIsOwnerAndHobScoped(t *testing.T) {
	s := chatJobService(t, Options{})
	addTestJob(t, s, testOwner, Job{ID: "job-1", Title: "Pricing scan", Outcome: "Compare three vendors", Bot: "fern", State: "working"})
	addTestJob(t, s, "user:bob", Job{ID: "job-2", Title: "Bob's scan", Outcome: "Private", Bot: "fern", State: "working"})
	for _, tc := range []struct{ name, owner, bot, job string }{
		{"another owner's job", testOwner, "fern", "job-2"},
		{"the job of another hob", testOwner, "pip", "job-1"},
		{"an unknown job", testOwner, "fern", "job-9"},
		{"no hob", testOwner, "", "job-1"},
		{"an owner with no workspace", "user:carol", "fern", "job-1"},
	} {
		if got, err := s.ChatJob(tc.owner, tc.bot, tc.job); !errors.Is(err, errNotFound) || got != "" {
			t.Fatalf("%s: %q, %v", tc.name, got, err)
		}
	}
	got, err := s.ChatJob(testOwner, "fern", "job-1")
	if err != nil || !strings.Contains(got, "Job: Pricing scan\nState: working") || !strings.Contains(got, "Compare three vendors") || strings.Contains(got, "Private") {
		t.Fatalf("context: %q, %v", got, err)
	}
}

func TestChatJobContextIsBounded(t *testing.T) {
	s := chatJobService(t, Options{})
	title := strings.Repeat("T", chatTitleBytes+100)
	outcome := strings.Repeat("o", jobContextOutcomeBytes+100)
	report := strings.Repeat("r", jobContextReportBytes+100)
	addTestJob(t, s, testOwner, Job{ID: "job-1", Title: title, Outcome: outcome, Bot: "fern", State: "working", Task: "task-1", Artifact: "job-1"})
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Artifacts["job-1"] = &Artifact{ID: "job-1", Title: "Pricing scan", Bot: "fern", Versions: []Version{{Number: 1, Text: "old"}, {Number: 2, Text: report}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sixty := 60
	s.recordProgress(testOwner, Progress{Task: "task-1", Bot: "fern", Step: strings.Repeat("é", jobContextStepRunes+10), Percent: &sixty, Updated: time.Now().UTC()})
	got, err := s.ChatJob(testOwner, "fern", "job-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Job: " + strings.Repeat("T", chatTitleBytes) + "\n",
		"\n" + strings.Repeat("o", jobContextOutcomeBytes) + "\n[Request excerpt ends here.]\n",
		"Latest step: " + strings.Repeat("é", jobContextStepRunes) + " (60%)\n",
		"Latest report: Pricing scan (version 2)\n" + strings.Repeat("r", jobContextReportBytes) + "\n[Report excerpt ends here.]\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("context missing %.60q…", want)
		}
	}
	if strings.Contains(got, strings.Repeat("T", chatTitleBytes+1)) || strings.Contains(got, strings.Repeat("o", jobContextOutcomeBytes+1)) || strings.Contains(got, strings.Repeat("é", jobContextStepRunes+1)) || strings.Contains(got, strings.Repeat("r", jobContextReportBytes+1)) || !utf8.ValidString(got) {
		t.Fatal("context went past a cap")
	}
	limit := len("Job: \nState: working\n\nRequest:\n\n") + chatTitleBytes + jobContextOutcomeBytes + len("\n[Request excerpt ends here.]") + 512 + 2*jobContextStepRunes + jobContextReportBytes + chatTitleBytes
	if len(got) > limit {
		t.Fatalf("context is %d bytes, over %d", len(got), limit)
	}
}

func TestChatJobLeavesOutAnotherHobsReport(t *testing.T) {
	s := chatJobService(t, Options{})
	addTestJob(t, s, testOwner, Job{ID: "job-1", Title: "Handoff", Outcome: "Continue", Bot: "fern", State: "working", Artifact: "pip-report"})
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Artifacts["pip-report"] = &Artifact{ID: "pip-report", Title: "Pip's report", Bot: "pip", Versions: []Version{{Number: 1, Text: "Pip's findings"}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ChatJob(testOwner, "fern", "job-1"); err != nil || strings.Contains(got, "Pip's findings") || strings.Contains(got, "Latest report") {
		t.Fatalf("context: %q, %v", got, err)
	}
}

func TestNoteJobReplyKeepsTheLatestReplies(t *testing.T) {
	s := chatJobService(t, Options{})
	addTestJob(t, s, testOwner, Job{ID: "job-1", Title: "Scan", Outcome: "Scan", Bot: "fern", State: "working"})
	const sent = jobReplyLimit + 5
	for i := range sent {
		if err := s.NoteJobReply(testOwner, "job-1", JobReply{ID: fmt.Sprintf("chat-%02d", i), Turn: fmt.Sprintf("turn-%02d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	replies := s.state[testOwner].Jobs["job-1"].Replies
	if len(replies) != jobReplyLimit || replies[0].ID != fmt.Sprintf("chat-%02d", sent-jobReplyLimit) || replies[len(replies)-1].ID != fmt.Sprintf("chat-%02d", sent-1) || replies[0].At.IsZero() {
		t.Fatalf("kept %d replies from %s to %s", len(replies), replies[0].ID, replies[len(replies)-1].ID)
	}
	// A resumed reply notes the same request under its new turn: it replaces the old entry.
	last := replies[len(replies)-1].ID
	if err := s.NoteJobReply(testOwner, "job-1", JobReply{ID: last, Turn: "turn-resumed"}); err != nil {
		t.Fatal(err)
	}
	replies = s.state[testOwner].Jobs["job-1"].Replies
	same := 0
	for _, r := range replies {
		if r.ID == last {
			same++
		}
	}
	if same != 1 || replies[len(replies)-1].Turn != "turn-resumed" {
		t.Fatalf("a resumed reply was not recorded in place: %d entries for %s", same, last)
	}
	if err := s.NoteJobReply("user:bob", "job-1", JobReply{ID: "chat-x", Turn: "turn-x"}); !errors.Is(err, errNotFound) {
		t.Fatalf("another owner recorded a reply: %v", err)
	}
	if err := s.NoteJobReply(testOwner, "job-1", JobReply{ID: "chat-x"}); !errors.Is(err, errJobReply) {
		t.Fatalf("reply without a turn: %v", err)
	}
}

// A reply to a job waiting for approval only talks to the hob.
func TestReplyWhileWaitingLeavesTheJobAndItsApprovalAlone(t *testing.T) {
	s := chatJobService(t, Options{})
	waiting := Job{ID: "job-1", Title: "Scan", Outcome: "Scan", Bot: "fern", Team: "hollow", State: "waiting", Task: "task-1", Created: time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC), Origin: "schedule:s1"}
	addTestJob(t, s, testOwner, waiting)
	if err := s.NoteJobReply(testOwner, "job-1", JobReply{ID: "chat-1", Turn: "turn-1"}); err != nil {
		t.Fatal(err)
	}
	after := *s.state[testOwner].Jobs["job-1"]
	if len(after.Replies) != 1 {
		t.Fatalf("reply not recorded: %+v", after.Replies)
	}
	after.Replies = nil
	if !reflect.DeepEqual(after, waiting) {
		t.Fatalf("reply changed the job: %+v", after)
	}
}

func postSampleTurn(t *testing.T, s *Service, owner, body string) (int, string) {
	t.Helper()
	w := httptest.NewRecorder()
	s.SampleConversation(w, httptest.NewRequest(http.MethodPost, "/v1/chat-turns", strings.NewReader(body)), owner)
	return w.Code, w.Body.String()
}

func TestSampleReplyToAWaitingJob(t *testing.T) {
	s := chatJobService(t, SampleOptions())
	const owner = "user:james"
	s.seed(owner)
	before := *s.state[owner].Jobs["pricing-scan"]
	if before.State != "waiting" || before.Bot != "hazel" {
		t.Fatalf("sample job changed: %+v", before)
	}
	for _, tc := range []struct {
		name, body string
		code       int
		text       string
	}{
		{"job of another hob", `{"id":"chat-reply-0","bot":"quill","message":"Any news?","job":"pricing-scan"}`, http.StatusNotFound, "job unavailable in this conversation"},
		{"job with a report", `{"id":"chat-reply-0","bot":"hazel","message":"Any news?","job":"pricing-scan","report":{"id":"support-report","version":1}}`, http.StatusBadRequest, "reply to a job in its hob's conversation"},
		{"unknown job", `{"id":"chat-reply-0","bot":"hazel","message":"Any news?","job":"nope"}`, http.StatusNotFound, "job unavailable in this conversation"},
		{"reply", `{"id":"chat-reply-1","bot":"hazel","message":"Can you include the March prices too?","job":"pricing-scan"}`, http.StatusOK, `"job":"pricing-scan"`},
	} {
		if code, body := postSampleTurn(t, s, owner, tc.body); code != tc.code || !strings.Contains(body, tc.text) {
			t.Fatalf("%s: %d %s", tc.name, code, body)
		}
	}
	after := *s.state[owner].Jobs["pricing-scan"]
	if len(after.Replies) != 1 || after.Replies[0].ID != "chat-reply-1" || after.State != "waiting" || after.Task != before.Task {
		t.Fatalf("reply changed the waiting job: %+v", after)
	}
	w := httptest.NewRecorder()
	s.Serve(w, httptest.NewRequest(http.MethodPost, "/v1/hearth/jobs/pricing-scan", strings.NewReader(`{"action":"approve"}`)), owner)
	if w.Code != http.StatusOK || s.state[owner].Jobs["pricing-scan"].State != "working" {
		t.Fatalf("approval after a reply: %d %s", w.Code, w.Body)
	}
}

func TestDeliveryRecordsItsTask(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.PostDelivery(t.Context(), testOwner, "fern", "hollow", "turn-1", "task-1", "Halfway notes", "Two of three read.", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	reminder, err := s.PostReminder(t.Context(), testOwner, "fern", "hollow", "r1", "Stretch", false)
	if err != nil {
		t.Fatal(err)
	}
	if s, err = Open(dir, Options{}); err != nil {
		t.Fatal(err)
	}
	snap := getSnapshot(t, s, testOwner)
	tasks := map[string]string{}
	for _, d := range snap.Deliveries {
		tasks[d.ID] = d.Task
	}
	if tasks[id] != "task-1" || tasks[reminder] != "" {
		t.Fatalf("delivery tasks after restart: %v", tasks)
	}
}

// preReplyWorkspace is a record saved before jobs had replies and deliveries had a task.
const preReplyWorkspace = `{"jobs":{"job-1":{"title":"Scan","outcome":"Compare","bot":"fern","team":"hollow","formats":["pdf"],"context":"","id":"job-1","created":"2026-12-09T08:00:00Z","state":"waiting","task":"task-1","origin":"schedule:s1"}},"artifacts":{},"deliveries":{"note-1":{"id":"note-1","title":"Halfway","kind":"update","text":"Two read.","bot":"fern","team":"hollow","date":"2026-12-09T08:04:00Z","turn":"turn-1","read":false,"archived":false}},"schedules":{},"monitors":{},"notes":{},"prefs":{"sound":false,"checksPaused":false,"quietStart":"","quietEnd":"","timezone":"UTC"},"sample":"healthy"}`

func TestJobAndDeliveryDecodePreReplyRecord(t *testing.T) {
	store := &memWorkspaceStore{records: map[string]WorkspaceRecord{testOwner: {Revision: 3, Data: []byte(preReplyWorkspace)}}}
	s, err := OpenReplicated(t.TempDir(), Options{}, store)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	w := s.state[testOwner]
	if j, d := w.Jobs["job-1"], w.Deliveries["note-1"]; j == nil || j.Replies != nil || j.State != "waiting" || d == nil || d.Task != "" {
		t.Fatalf("decoded %+v and %+v", j, d)
	}
	if err := s.edit(testOwner, func(w *workspace) error { w.Notes["saved"] = "yes"; return nil }); err != nil {
		t.Fatal(err)
	}
	var before, after struct {
		Jobs       map[string]any `json:"jobs"`
		Deliveries map[string]any `json:"deliveries"`
	}
	if err := json.Unmarshal([]byte(preReplyWorkspace), &before); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(store.records[testOwner].Data, &after); err != nil {
		t.Fatal(err)
	}
	// The only addition on save is the backfilled job number.
	if job, ok := after.Jobs["job-1"].(map[string]any); !ok || job["number"] != float64(1) {
		t.Fatalf("job number not backfilled: %v", after.Jobs["job-1"])
	} else {
		delete(job, "number")
	}
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("jobs or deliveries changed on save:\n%s", store.records[testOwner].Data)
	}
}
