package hearth

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"
)

// contractsFixture is shared with the web contract tests, so Go and TypeScript check the same sample.
var contractsFixture = filepath.Join("..", "..", "web", "src", "hearth", "contracts.fixture.json")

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
	checks := map[string]func(*testing.T, json.RawMessage){
		"dailyAgenda":           func(*testing.T, json.RawMessage) {}, // checked in internal/google/calendar
		"scheduleOnce":          schedule,
		"scheduleOnceCompleted": schedule,
		"scheduleCustom":        schedule,
		"schedulePreviewCustom": preview,
		"schedulePreviewOnce":   preview,
		"progressJob":           progress,
		"progressTurn":          progress,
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
