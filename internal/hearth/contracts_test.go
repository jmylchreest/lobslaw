package hearth

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// contractsFixture is shared with the web contract tests, so Go and TypeScript check the same sample.
var contractsFixture = filepath.Join("..", "..", "web", "src", "lib", "contracts.fixture.json")

// fixtureReport is the latest version of the report the search section finds.
const fixtureReport = "## Summary\n\nWe compared the published plans of five vendors over the quarter.\n\nThree vendors raised pricing for the team tier in November, one cut it, and one moved seats into a new bundle. Each figure below links to its source page, captured on 8 December.\n\n## Findings\n\n1. Team tiers rose by 12% on average."

// fixtureNow is the instant the fixture's run times were computed from.
var fixtureNow = time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)

// strictRoundTrip fails on unknown fields or a re-encoding that differs, catching renamed or dropped fields.
func strictRoundTrip[T any](t *testing.T, raw json.RawMessage) T {
	t.Helper()
	var v T
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&v); err != nil {
		t.Fatal(err)
	}
	if d.Decode(new(any)) != io.EOF {
		t.Fatal("trailing data after the section")
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var want, got any
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("re-encoded\n%s\nwant\n%s", out, raw)
	}
	return v
}

// checkFixtureSchedule binds a schedule to the server's own validation and next-run calculation.
func checkFixtureSchedule(t *testing.T, a Schedule) {
	t.Helper()
	normalised := a
	normalised.Days = slices.Clone(a.Days)
	if err := normaliseSchedule(&normalised, fixtureNow); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(normalised.Days, a.Days) {
		t.Fatalf("days are not canonical: %v, want %v", a.Days, normalised.Days)
	}
	next, err := nextTime(a, fixtureNow)
	if err != nil {
		t.Fatal(err)
	}
	if !next.Equal(a.Next) {
		t.Fatalf("next is %v, nextTime gives %v", a.Next, next)
	}
}

func TestContractsFixture(t *testing.T) {
	data, err := os.ReadFile(contractsFixture)
	if err != nil {
		t.Fatal(err)
	}
	var sections map[string]json.RawMessage
	if err := json.Unmarshal(data, &sections); err != nil {
		t.Fatal(err)
	}
	schedule := func(t *testing.T, raw json.RawMessage) {
		checkFixtureSchedule(t, strictRoundTrip[Schedule](t, raw))
	}
	preview := func(t *testing.T, raw json.RawMessage) {
		p := strictRoundTrip[SchedulePreview](t, raw)
		checkFixtureSchedule(t, p.Schedule)
		runs, err := previewRuns(p.Schedule, fixtureNow)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.EqualFunc(runs, p.Runs, time.Time.Equal) {
			t.Fatalf("runs are %v, previewRuns gives %v", p.Runs, runs)
		}
	}
	progress := func(t *testing.T, raw json.RawMessage) {
		p := strictRoundTrip[Progress](t, raw)
		if (p.Task == "") == (p.Turn == "") || p.Job != "" && p.Task == "" {
			t.Fatalf("progress needs a task or a turn, and a job only with a task: %+v", p)
		}
		if !validProgressStep(p.Step) {
			t.Fatalf("step %q would be rejected", p.Step)
		}
		if p.Percent != nil {
			if _, err := ParseProgressPercent(strconv.Itoa(*p.Percent)); err != nil {
				t.Fatal(err)
			}
		}
	}
	search := func(t *testing.T, raw json.RawMessage) {
		res := strictRoundTrip[SearchResponse](t, raw)
		if len(res.Query) > searchQueryMaxBytes || utf8.RuneCountInString(res.Query) < searchQueryMinRunes || len(res.Results) > searchResultLimit {
			t.Fatalf("response outside the search caps: %+v", res)
		}
		for _, r := range res.Results {
			if !slices.Contains(searchKindOrder[:], r.Type) || !strings.HasPrefix(r.Link, "/") || utf8.RuneCountInString(r.Snippet) > searchSnippetRunes {
				t.Fatalf("result outside the contract: %+v", r)
			}
		}
		// Real server output: the custom schedule, a v2 report, and its job and delivery, which the artifact replaces.
		var a Schedule
		if err := json.Unmarshal(sections["scheduleCustom"], &a); err != nil {
			t.Fatal(err)
		}
		reported := time.Date(2026, 12, 8, 17, 10, 0, 0, time.UTC)
		w := newWorkspace()
		w.Schedules[a.ID] = &a
		w.Artifacts["job-123"] = &Artifact{ID: "job-123", Title: "Competitor pricing scan", Bot: "quill", Team: "team-1", Versions: []Version{
			{Number: 1, Text: "First pass.", Date: reported.Add(-time.Hour), Job: "job-122"},
			{Number: 2, Text: fixtureReport, Date: reported, Job: "job-123"},
		}}
		w.Jobs["job-123"] = &Job{ID: "job-123", Title: "Competitor pricing scan", Outcome: "Compare competitor pricing pages", Bot: "quill", Team: "team-1", State: "delivered", Artifact: "job-123", Created: reported.Add(-time.Hour)}
		w.Deliveries["job-123"] = &Delivery{ID: "job-123", Title: "Competitor pricing scan", Kind: "result", Bot: "quill", Team: "team-1", Date: reported, Artifact: "job-123", Version: 2}
		code, _, body := getSearch(t, searchService(t, map[string]*workspace{testOwner: w}), testOwner, res.Query)
		var got, want any
		if err := json.Unmarshal([]byte(body), &got); err != nil || code != http.StatusOK {
			t.Fatalf("%d %s", code, body)
		}
		if err := json.Unmarshal(raw, &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("the server returns\n%s", body)
		}
	}
	checks := map[string]func(*testing.T, json.RawMessage){
		"dailyAgenda":           func(*testing.T, json.RawMessage) {}, // checked in internal/google/calendar
		"jobReplyRequest":       func(t *testing.T, raw json.RawMessage) { checkJobReplyRequest(t, sections["jobWithReplies"], raw) },
		"jobWithReplies":        checkJobWithReplies,
		"deliveryWithTask":      checkDeliveryWithTask,
		"jobWithNumber":         checkJobWithNumber,
		"scheduleOnce":          schedule,
		"scheduleOnceCompleted": schedule,
		"scheduleCustom":        schedule,
		"schedulePreviewCustom": preview,
		"schedulePreviewOnce":   preview,
		"progressJob":           progress,
		"progressTurn":          progress,
		"search":                search,
	}
	for name, raw := range sections {
		check, ok := checks[name]
		if !ok {
			t.Errorf("fixture section %q has no Go check", name)
			continue
		}
		t.Run(name, func(t *testing.T) { check(t, raw) })
	}
	for name := range checks {
		if _, ok := sections[name]; !ok {
			t.Errorf("fixture has no %q section", name)
		}
	}
}

func sameJSON(t *testing.T, value any, raw json.RawMessage) {
	t.Helper()
	out, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("the server gives\n%s", out)
	}
}

// checkJobWithReplies rebuilds the section by recording its replies on the job.
func checkJobWithReplies(t *testing.T, raw json.RawMessage) {
	j := strictRoundTrip[Job](t, raw)
	s := chatJobService(t, Options{})
	replies := j.Replies
	j.Replies = nil
	addTestJob(t, s, testOwner, j)
	for _, r := range replies {
		if err := s.NoteJobReply(testOwner, j.ID, r); err != nil {
			t.Fatal(err)
		}
	}
	sameJSON(t, getSnapshot(t, s, testOwner).Jobs[0], raw)
}

// checkJobReplyRequest sends the section to the sample conversation, which takes the console's fields.
func checkJobReplyRequest(t *testing.T, job, raw json.RawMessage) {
	var in sampleTurnRequest
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		t.Fatal(err)
	}
	s := chatJobService(t, SampleOptions())
	addTestJob(t, s, testOwner, strictRoundTrip[Job](t, job))
	if code, body := postSampleTurn(t, s, testOwner, string(raw)); code != http.StatusOK {
		t.Fatalf("the sample conversation refuses the request: %d %s", code, body)
	}
	replies := s.state[testOwner].Jobs[in.Job].Replies
	if in.Job == "" || in.Bot == "" || replies[len(replies)-1].ID != in.ID {
		t.Fatalf("reply not recorded on %q: %+v", in.Job, replies)
	}
}

// checkDeliveryWithTask rebuilds the section through PostDelivery; only the posting time is taken from it.
func checkDeliveryWithTask(t *testing.T, raw json.RawMessage) {
	want := strictRoundTrip[Delivery](t, raw)
	s := chatJobService(t, Options{})
	if _, err := s.PostDelivery(t.Context(), testOwner, want.Bot, want.Team, want.Turn, want.Task, want.Title, want.Text, "", "", false); err != nil {
		t.Fatal(err)
	}
	got := getSnapshot(t, s, testOwner).Deliveries[0]
	got.Date = want.Date
	sameJSON(t, got, raw)
}

// checkJobWithNumber queues a first job, then the section's job, which must be issued number 2.
func checkJobWithNumber(t *testing.T, raw json.RawMessage) {
	j := strictRoundTrip[Job](t, raw)
	j.Number = 0
	s := chatJobService(t, Options{})
	if err := s.edit(testOwner, func(w *workspace) error {
		if err := queue(w, Job{ID: "job-first", Created: j.Created.Add(-time.Hour), State: "queued"}); err != nil {
			return err
		}
		return queue(w, j)
	}); err != nil {
		t.Fatal(err)
	}
	sameJSON(t, getSnapshot(t, s, testOwner).Jobs[0], raw)
}
