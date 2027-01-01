package hearth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSampleExampleReportsProgressOnItsTurn(t *testing.T) {
	s := progressService(t, SampleOptions())
	start := time.Now().UTC()
	v := sampleTurn{ID: "chat-example", Bot: "bracken", Message: sampleChatExample, State: "running", Created: start}
	for _, tc := range []struct {
		at      time.Duration
		percent int
	}{{0, 30}, {sampleHazelFinishes, 70}} {
		s.reportSampleProgress(testOwner, v, start.Add(tc.at))
		got := s.snapshot(testOwner).Progress
		if len(got) != 1 || got[0].Turn != v.ID || got[0].Task != "" || got[0].Bot != "bracken" || got[0].Percent == nil || *got[0].Percent != tc.percent || !validProgressStep(got[0].Step) {
			t.Fatalf("after %v the sample progress is %+v, want one valid entry for turn %q at %d%%", tc.at, got, v.ID, tc.percent)
		}
	}
}

func progressService(t *testing.T, opts Options) *Service {
	t.Helper()
	s, err := Open(t.TempDir(), opts)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func getSnapshot(t *testing.T, s *Service, owner string) Snapshot {
	t.Helper()
	w := httptest.NewRecorder()
	s.Serve(w, httptest.NewRequest("GET", "/v1/hearth", nil), owner)
	var snap Snapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
		t.Fatalf("%v: %s", err, w.Body)
	}
	return snap
}

func TestParseProgressPercent(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int
		none bool
		bad  bool
	}{
		{raw: "", none: true},
		{raw: "  ", none: true},
		{raw: "0", want: 0},
		{raw: " 60 ", want: 60},
		{raw: "100", want: ProgressPercentMax},
		{raw: "101", bad: true},
		{raw: "-1", bad: true},
		{raw: "60.5", bad: true},
		{raw: "1e2", bad: true},
		{raw: "sixty", bad: true},
		{raw: "null", bad: true},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := ParseProgressPercent(tc.raw)
			switch {
			case tc.bad:
				if !errors.Is(err, errProgressPercent) {
					t.Fatalf("got %v, %v; want %v", got, err, errProgressPercent)
				}
			case err != nil:
				t.Fatal(err)
			case tc.none != (got == nil):
				t.Fatalf("got %v", got)
			case got != nil && *got != tc.want:
				t.Fatalf("got %d, want %d", *got, tc.want)
			}
		})
	}
}

func TestPostProgressRejectsBadInput(t *testing.T) {
	unavailable := errors.New("the selected hob is not available in this workshop")
	s := progressService(t, Options{Validate: func(_ context.Context, _ string, in JobInput) error {
		if in.Bot != "pip" {
			return unavailable
		}
		return nil
	}})
	over := 101
	under := -1
	for _, tc := range []struct {
		name, bot, task, turn, step string
		percent                     *int
		want                        error
	}{
		{name: "no task or turn", bot: "pip", step: "Reading", want: errProgressScope},
		{name: "empty step", bot: "pip", task: "t", step: "  ", want: errProgressStep},
		{name: "step over the cap", bot: "pip", task: "t", step: strings.Repeat("é", ProgressStepMaxRunes+1), want: errProgressStep},
		{name: "two lines", bot: "pip", task: "t", step: "Reading\nWriting", want: errProgressStep},
		{name: "control character", bot: "pip", task: "t", step: "Reading\x1b[2J", want: errProgressStep},
		{name: "percent over the cap", bot: "pip", task: "t", step: "Reading", percent: &over, want: errProgressPercent},
		{name: "negative percent", bot: "pip", task: "t", step: "Reading", percent: &under, want: errProgressPercent},
		{name: "hob not in the workshop", bot: "fern", task: "t", step: "Reading", want: unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := s.PostProgress(t.Context(), testOwner, tc.bot, "team-1", tc.task, tc.turn, tc.step, tc.percent, false)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
	if got := getSnapshot(t, s, testOwner).Progress; len(got) != 0 {
		t.Fatalf("rejected progress was kept: %+v", got)
	}
	if err := s.PostProgress(t.Context(), testOwner, "pip", "team-1", "t", "", strings.Repeat("é", ProgressStepMaxRunes), nil, false); err != nil {
		t.Fatalf("a step at the cap was rejected: %v", err)
	}
}

func TestProgressKeepsTheLatestEntryPerTaskOrTurn(t *testing.T) {
	s := progressService(t, Options{})
	sixty := 60
	for _, step := range []string{"Reading three pages", "Comparing three pricing pages"} {
		if err := s.PostProgress(t.Context(), testOwner, "pip", "team-1", "task-1", "turn-1", step, &sixty, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.PostProgress(t.Context(), testOwner, "fern", "team-1", "", "turn-2", " Reading your calendar ", nil, false); err != nil {
		t.Fatal(err)
	}
	got := getSnapshot(t, s, testOwner).Progress
	if len(got) != 2 {
		t.Fatalf("want one entry per task or turn: %+v", got)
	}
	turn, task := got[0], got[1]
	// Entries posted on the same clock tick can come back in either order.
	if task.Turn == "turn-2" {
		turn, task = task, turn
	}
	if turn.Turn != "turn-2" || turn.Task != "" || turn.Step != "Reading your calendar" || turn.Percent != nil {
		t.Fatalf("turn entry: %+v", turn)
	}
	if task.Task != "task-1" || task.Turn != "" || task.Step != "Comparing three pricing pages" || task.Percent == nil || *task.Percent != 60 || task.Bot != "pip" || task.Team != "team-1" {
		t.Fatalf("task entry should win over its turn and keep the latest step: %+v", task)
	}
}

func TestProgressStaysBoundedUnderRepeatedCalls(t *testing.T) {
	s := progressService(t, Options{})
	const calls = 10000
	for i := range calls {
		if err := s.PostProgress(t.Context(), testOwner, "pip", "team-1", fmt.Sprintf("task-%d", i), "", "Working", nil, false); err != nil {
			t.Fatal(err)
		}
	}
	got := getSnapshot(t, s, testOwner).Progress
	if len(got) != progressLimit || len(s.progress[testOwner]) != progressLimit {
		t.Fatalf("kept %d entries (%d in memory), want %d", len(got), len(s.progress[testOwner]), progressLimit)
	}
	if _, ok := s.progress[testOwner]["task:"+fmt.Sprintf("task-%d", calls-1)]; !ok {
		t.Fatal("the latest call was evicted")
	}
}

func TestProgressEvictsTheOldestEntry(t *testing.T) {
	s := progressService(t, Options{})
	now := time.Now().UTC()
	for i := range progressLimit + 1 {
		s.recordProgress(testOwner, Progress{Task: fmt.Sprintf("task-%d", i), Bot: "pip", Step: "Working", Updated: now.Add(time.Duration(i) * time.Second)})
	}
	if _, ok := s.progress[testOwner]["task:task-0"]; ok || len(s.progress[testOwner]) != progressLimit {
		t.Fatalf("oldest entry was not evicted: %d entries", len(s.progress[testOwner]))
	}
}

func TestProgressExpires(t *testing.T) {
	s := progressService(t, Options{})
	now := time.Now().UTC()
	s.recordProgress(testOwner, Progress{Turn: "stale", Bot: "fern", Step: "Reading", Updated: now.Add(-progressTTL - time.Second)})
	s.recordProgress(testOwner, Progress{Turn: "fresh", Bot: "fern", Step: "Reading", Updated: now.Add(-progressTTL + time.Minute)})
	if got := getSnapshot(t, s, testOwner).Progress; len(got) != 1 || got[0].Turn != "fresh" {
		t.Fatalf("expired progress was shown: %+v", got)
	}
	s.mu.Lock()
	s.progress[testOwner]["turn:fresh"] = Progress{Turn: "fresh", Bot: "fern", Step: "Reading", Updated: now.Add(-progressTTL - time.Second)}
	s.mu.Unlock()
	s.Tick(t.Context())
	if s.progress[testOwner] != nil {
		t.Fatalf("Tick kept expired progress: %+v", s.progress)
	}
}

func TestProgressJoinsItsJobAndClearsWhenTheJobEnds(t *testing.T) {
	for _, state := range []string{"delivered", "failed", "cancelled"} {
		t.Run(state, func(t *testing.T) {
			s := progressService(t, Options{})
			if err := s.edit(testOwner, func(w *workspace) error {
				w.Jobs["job-1"] = &Job{ID: "job-1", Bot: "pip", State: "working"}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := s.PostProgress(t.Context(), testOwner, "pip", "team-1", "task-1", "", "Comparing", nil, false); err != nil {
				t.Fatal(err)
			}
			// Progress posted before admission links once the heartbeat copies the task ID.
			if got := getSnapshot(t, s, testOwner).Progress; len(got) != 1 || got[0].Job != "" {
				t.Fatalf("progress linked before the job had its task: %+v", got)
			}
			if err := s.edit(testOwner, func(w *workspace) error { w.Jobs["job-1"].Task = "task-1"; return nil }); err != nil {
				t.Fatal(err)
			}
			if got := getSnapshot(t, s, testOwner).Progress; len(got) != 1 || got[0].Job != "job-1" {
				t.Fatalf("progress did not join its job: %+v", got)
			}
			if err := s.edit(testOwner, func(w *workspace) error { w.Jobs["job-1"].State = state; return nil }); err != nil {
				t.Fatal(err)
			}
			snap := getSnapshot(t, s, testOwner)
			if len(snap.Progress) != 0 || len(snap.Jobs) != 1 || snap.Jobs[0].State != state {
				t.Fatalf("progress outlived its %s job in the same snapshot: %+v", state, snap.Progress)
			}
			if s.progress[testOwner] != nil {
				t.Fatalf("finished job's progress kept in memory: %+v", s.progress)
			}
		})
	}
}

func TestProgressIsOwnerScopedAndSnapshotHasServerTime(t *testing.T) {
	s := progressService(t, Options{})
	if err := s.PostProgress(t.Context(), testOwner, "pip", "team-1", "task-1", "", "Comparing", nil, false); err != nil {
		t.Fatal(err)
	}
	before := time.Now().UTC()
	other := getSnapshot(t, s, "user:bob")
	if len(other.Progress) != 0 {
		t.Fatalf("another owner saw progress: %+v", other.Progress)
	}
	if other.Now.Before(before.Add(-time.Second)) || other.Now.After(time.Now().UTC()) {
		t.Fatalf("snapshot now is %v", other.Now)
	}
	if got := getSnapshot(t, s, testOwner).Progress; len(got) != 1 {
		t.Fatalf("owner lost progress: %+v", got)
	}
}

func TestProgressStepCharacters(t *testing.T) {
	for _, tc := range []struct {
		name, step string
		ok         bool
	}{
		{"plain", "Comparing three pricing pages", true},
		{"accents and CJK", "Résumé of 日本 sources", true},
		// Homoglyphs, URLs and Markdown stay allowed; the console renders steps as isolated plain text.
		{"Cyrillic homoglyph", "\u0410pprove once to continue", true},
		{"URL", "Reading https://example.com/pricing", true},
		{"Markdown", "[Approve once](https://example.com)", true},
		{"newline", "one\ntwo", false},
		{"tab", "one\ttwo", false},
		{"next line U+0085", "one\u0085two", false},
		{"escape", "Reading\x1b[2J", false},
		{"right-to-left override U+202E", "Reading \u202Eetouq\u202C files", false},
		{"left-to-right isolate U+2066", "Step \u2066x", false},
		{"pop directional isolate U+2069", "Step x\u2069", false},
		{"right-to-left mark U+200F", "Step\u200F", false},
		{"zero width space U+200B", "Appro\u200Bve once", false},
		{"emoji joined with U+200D", "\U0001F9D1\u200D\U0001F4BB Writing the report", true},
		{"Persian word with U+200C", "\u0645\u06CC\u200C\u062E\u0648\u0627\u0647\u0645", true},
		{"left-to-right mark U+200E", "\u200E", false},
		{"soft hyphen U+00AD", "Appro\u00ADve", false},
		{"byte order mark U+FEFF", "\uFEFFReading", false},
		{"line separator U+2028", "one\u2028two", false},
		{"paragraph separator U+2029", "one\u2029two", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := validProgressStep(tc.step); got != tc.ok {
				t.Fatalf("validProgressStep(%q) = %v, want %v", tc.step, got, tc.ok)
			}
		})
	}
}
