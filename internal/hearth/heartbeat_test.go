package hearth

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const london = "Europe/London"

// cadenceNow is a Wednesday in winter, when London is on UTC.
var cadenceNow = time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)

func utc(year int, month time.Month, day, hour, minute int) time.Time {
	return time.Date(year, month, day, hour, minute, 0, 0, time.UTC)
}

func TestNextTimeForEachCadence(t *testing.T) {
	for _, tc := range []struct {
		name     string
		schedule Schedule
		after    time.Time
		want     time.Time
		wantErr  error
		errText  string
	}{
		{name: "quick", schedule: Schedule{Cadence: CadenceQuick}, after: cadenceNow, want: cadenceNow.Add(quickInterval)},
		{name: "daily later today", schedule: Schedule{Cadence: CadenceDaily, Time: "09:00", Timezone: "UTC"}, after: cadenceNow, want: utc(2026, 12, 9, 9, 0)},
		{name: "daily at its own instant moves to tomorrow", schedule: Schedule{Cadence: CadenceDaily, Time: "08:00", Timezone: "UTC"}, after: cadenceNow, want: utc(2026, 12, 10, 8, 0)},
		{name: "weekdays skip the weekend", schedule: Schedule{Cadence: CadenceWeekdays, Time: "08:00", Timezone: "UTC"}, after: utc(2026, 12, 11, 10, 0), want: utc(2026, 12, 14, 8, 0)},
		{name: "weekly finds next week", schedule: Schedule{Cadence: CadenceWeekly, Time: "08:00", Timezone: "UTC"}, after: utc(2026, 12, 14, 8, 0), want: utc(2026, 12, 21, 8, 0)},
		{name: "custom picks the next listed day", schedule: Schedule{Cadence: CadenceCustom, Days: []time.Weekday{time.Monday, time.Wednesday, time.Friday}, Time: "07:00", Timezone: london}, after: cadenceNow, want: utc(2026, 12, 11, 7, 0)},
		{name: "custom single day finds next week", schedule: Schedule{Cadence: CadenceCustom, Days: []time.Weekday{time.Wednesday}, Time: "07:00", Timezone: london}, after: cadenceNow, want: utc(2026, 12, 16, 7, 0)},
		{name: "custom uses the schedule's zone", schedule: Schedule{Cadence: CadenceCustom, Days: []time.Weekday{time.Monday}, Time: "07:00", Timezone: "America/New_York"}, after: cadenceNow, want: utc(2026, 12, 14, 12, 0)},
		{name: "once in winter", schedule: Schedule{Cadence: CadenceOnce, Date: "2026-12-24", Time: "09:00", Timezone: london}, after: cadenceNow, want: utc(2026, 12, 24, 9, 0)},
		{name: "once in summer time", schedule: Schedule{Cadence: CadenceOnce, Date: "2027-06-01", Time: "09:00", Timezone: london}, after: cadenceNow, want: utc(2027, 6, 1, 8, 0)},
		{name: "once whose time has passed", schedule: Schedule{Cadence: CadenceOnce, Date: "2026-12-09", Time: "08:00", Timezone: london}, after: cadenceNow, wantErr: errOnceDue},
		{name: "once in a DST gap", schedule: Schedule{Cadence: CadenceOnce, Date: "2027-03-28", Time: "01:30", Timezone: london}, after: cadenceNow, errText: "does not exist"},
		{name: "unknown cadence", schedule: Schedule{Cadence: "hourly", Time: "08:00", Timezone: "UTC"}, after: cadenceNow, wantErr: errNoCadence},
		{name: "missing cadence", schedule: Schedule{Time: "08:00", Timezone: "UTC"}, after: cadenceNow, wantErr: errNoCadence},
		{name: "host-local zone", schedule: Schedule{Cadence: CadenceDaily, Time: "08:00", Timezone: "Local"}, after: cadenceNow, errText: "IANA timezone"},
		{name: "bad time of day", schedule: Schedule{Cadence: CadenceDaily, Time: "25:00", Timezone: "UTC"}, after: cadenceNow, errText: "time of day"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := nextTime(tc.schedule, tc.after)
			switch {
			case tc.wantErr != nil:
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("got %v, %v; want error %v", got, err, tc.wantErr)
				}
			case tc.errText != "":
				if err == nil || !strings.Contains(err.Error(), tc.errText) {
					t.Fatalf("got %v, %v; want error containing %q", got, err, tc.errText)
				}
			case err != nil:
				t.Fatal(err)
			case !got.Equal(tc.want) || got.Location() != time.UTC:
				t.Fatalf("got %v, want %v in UTC", got, tc.want)
			}
		})
	}
}

func TestPreviewRunsAcrossLondonClockChanges(t *testing.T) {
	for _, tc := range []struct {
		name     string
		schedule Schedule
		from     time.Time
		want     []time.Time
	}{
		{
			name:     "daily keeps its local time across the spring change",
			schedule: Schedule{Cadence: CadenceDaily, Time: "06:30", Timezone: london},
			from:     utc(2027, 3, 26, 12, 0),
			want:     []time.Time{utc(2027, 3, 27, 6, 30), utc(2027, 3, 28, 5, 30), utc(2027, 3, 29, 5, 30), utc(2027, 3, 30, 5, 30)},
		},
		{
			name:     "daily skips a time that does not exist on the change day",
			schedule: Schedule{Cadence: CadenceDaily, Time: "01:30", Timezone: london},
			from:     utc(2027, 3, 27, 12, 0),
			want:     []time.Time{utc(2027, 3, 29, 0, 30), utc(2027, 3, 30, 0, 30), utc(2027, 3, 31, 0, 30), utc(2027, 4, 1, 0, 30)},
		},
		{
			name:     "custom single day in the spring gap runs the week after",
			schedule: Schedule{Cadence: CadenceCustom, Days: []time.Weekday{time.Sunday}, Time: "01:30", Timezone: london},
			from:     utc(2027, 3, 21, 1, 30),
			want:     []time.Time{utc(2027, 4, 4, 0, 30), utc(2027, 4, 11, 0, 30), utc(2027, 4, 18, 0, 30), utc(2027, 4, 25, 0, 30)},
		},
		{
			name:     "daily keeps its local time across the autumn change",
			schedule: Schedule{Cadence: CadenceDaily, Time: "06:30", Timezone: london},
			from:     utc(2027, 10, 30, 0, 0),
			want:     []time.Time{utc(2027, 10, 30, 5, 30), utc(2027, 10, 31, 6, 30), utc(2027, 11, 1, 6, 30), utc(2027, 11, 2, 6, 30)},
		},
		{
			name:     "custom across the autumn change",
			schedule: Schedule{Cadence: CadenceCustom, Days: []time.Weekday{time.Sunday, time.Monday}, Time: "06:30", Timezone: london},
			from:     utc(2027, 10, 24, 12, 0),
			want:     []time.Time{utc(2027, 10, 25, 5, 30), utc(2027, 10, 31, 6, 30), utc(2027, 11, 1, 6, 30), utc(2027, 11, 7, 6, 30)},
		},
		{
			name:     "once has a single run",
			schedule: Schedule{Cadence: CadenceOnce, Date: "2027-03-28", Time: "06:30", Timezone: london},
			from:     cadenceNow,
			want:     []time.Time{utc(2027, 3, 28, 5, 30)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := previewRuns(tc.schedule, tc.from)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.EqualFunc(got, tc.want, time.Time.Equal) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// time.Date may pick either autumn 01:30, so this checks the wall clock and a single run.
func TestPreviewRunsAnAmbiguousAutumnTimeOnce(t *testing.T) {
	l, err := time.LoadLocation(london)
	if err != nil {
		t.Fatal(err)
	}
	runs, err := previewRuns(Schedule{Cadence: CadenceDaily, Time: "01:30", Timezone: london}, utc(2027, 10, 30, 12, 0))
	if err != nil {
		t.Fatal(err)
	}
	wantDays := []int{31, 1, 2, 3}
	if len(runs) != previewRunCount {
		t.Fatalf("got %d runs, want %d", len(runs), previewRunCount)
	}
	for i, r := range runs {
		local := r.In(l)
		if local.Day() != wantDays[i] || local.Hour() != 1 || local.Minute() != 30 {
			t.Fatalf("run %d is %v, want 01:30 on day %d", i, local, wantDays[i])
		}
	}
}

func TestNormaliseScheduleRules(t *testing.T) {
	days := func(d ...time.Weekday) []time.Weekday { return d }
	for _, tc := range []struct {
		name     string
		schedule Schedule
		wantDays []time.Weekday
		errText  string
	}{
		{name: "daily", schedule: Schedule{Cadence: CadenceDaily, Time: "08:00", Timezone: "UTC"}},
		{name: "weekdays", schedule: Schedule{Cadence: CadenceWeekdays, Time: "08:00", Timezone: "UTC"}},
		{name: "weekly", schedule: Schedule{Cadence: CadenceWeekly, Time: "08:00", Timezone: "UTC"}},
		{name: "quick", schedule: Schedule{Cadence: CadenceQuick}},
		{name: "custom days are sorted", schedule: Schedule{Cadence: CadenceCustom, Days: days(time.Friday, time.Monday, time.Wednesday)}, wantDays: days(time.Monday, time.Wednesday, time.Friday)},
		{name: "custom every day", schedule: Schedule{Cadence: CadenceCustom, Days: days(6, 5, 4, 3, 2, 1, 0)}, wantDays: days(0, 1, 2, 3, 4, 5, 6)},
		{name: "once", schedule: Schedule{Cadence: CadenceOnce, Date: "2026-12-24", Time: "09:00", Timezone: london}},
		{name: "once at an ambiguous autumn time", schedule: Schedule{Cadence: CadenceOnce, Date: "2027-10-31", Time: "01:30", Timezone: london}},
		{name: "once just inside a year", schedule: Schedule{Cadence: CadenceOnce, Date: "2027-12-09", Time: "09:00", Timezone: london}},

		{name: "missing cadence", schedule: Schedule{}, errText: "choose a schedule cadence"},
		{name: "unknown cadence", schedule: Schedule{Cadence: "hourly"}, errText: "choose a schedule cadence"},
		{name: "date on daily", schedule: Schedule{Cadence: CadenceDaily, Date: "2026-12-24"}, errText: "a date applies only to a one-off schedule"},
		{name: "date on custom", schedule: Schedule{Cadence: CadenceCustom, Date: "2026-12-24", Days: days(time.Monday)}, errText: "a date applies only to a one-off schedule"},
		{name: "days on weekly", schedule: Schedule{Cadence: CadenceWeekly, Days: days(time.Monday)}, errText: "days apply only to a custom schedule"},
		{name: "days on once", schedule: Schedule{Cadence: CadenceOnce, Date: "2026-12-24", Days: days(time.Monday)}, errText: "days apply only to a custom schedule"},
		{name: "custom without days", schedule: Schedule{Cadence: CadenceCustom}, errText: "choose at least one day"},
		{name: "custom day after Saturday", schedule: Schedule{Cadence: CadenceCustom, Days: days(7)}, errText: "choose days from Sunday to Saturday"},
		{name: "custom day before Sunday", schedule: Schedule{Cadence: CadenceCustom, Days: days(-1)}, errText: "choose days from Sunday to Saturday"},
		{name: "custom repeated day", schedule: Schedule{Cadence: CadenceCustom, Days: days(time.Monday, time.Friday, time.Monday)}, errText: "choose each day once"},
		{name: "once without a date", schedule: Schedule{Cadence: CadenceOnce, Time: "09:00", Timezone: london}, errText: "choose a date"},
		{name: "once with a non-ISO date", schedule: Schedule{Cadence: CadenceOnce, Date: "24/12/2026", Time: "09:00", Timezone: london}, errText: "choose a date"},
		{name: "once on a day that does not exist", schedule: Schedule{Cadence: CadenceOnce, Date: "2027-02-30", Time: "09:00", Timezone: london}, errText: "choose a date"},
		{name: "once in the past", schedule: Schedule{Cadence: CadenceOnce, Date: "2026-12-08", Time: "09:00", Timezone: london}, errText: "choose a date and time in the future"},
		{name: "once now", schedule: Schedule{Cadence: CadenceOnce, Date: "2026-12-09", Time: "08:00", Timezone: london}, errText: "choose a date and time in the future"},
		{name: "once in a DST gap", schedule: Schedule{Cadence: CadenceOnce, Date: "2027-03-28", Time: "01:30", Timezone: london}, errText: "that time does not exist on that date in Europe/London; choose another time"},
		{name: "once more than a year ahead", schedule: Schedule{Cadence: CadenceOnce, Date: "2027-12-11", Time: "09:00", Timezone: london}, errText: "choose a date within a year"},
		{name: "once in a host-local zone", schedule: Schedule{Cadence: CadenceOnce, Date: "2026-12-24", Time: "09:00", Timezone: "Local"}, errText: "choose an IANA timezone, such as UTC or Europe/London"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := tc.schedule
			err := normaliseSchedule(&a, cadenceNow)
			if tc.errText != "" {
				if err == nil || err.Error() != tc.errText {
					t.Fatalf("got %v, want %q", err, tc.errText)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantDays != nil && !slices.Equal(a.Days, tc.wantDays) {
				t.Fatalf("days %v, want %v", a.Days, tc.wantDays)
			}
		})
	}
}

func TestOnceScheduleCompletesWhateverTheOutcome(t *testing.T) {
	due := time.Now().UTC().Add(-time.Minute).Truncate(time.Minute)
	for _, tc := range []struct {
		name     string
		validate error
		last     *Job
		status   string
		wantJobs int
	}{
		{name: "queued", status: "Queued", wantJobs: 1},
		{name: "skipped while the previous run is active", last: &Job{ID: "working", State: "working"}, status: "Skipped; previous run is still active", wantJobs: 1},
		{name: "hob cannot be dispatched", validate: errors.New("hob disabled"), status: "Cannot dispatch: assigned hob is unavailable", wantJobs: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Open(t.TempDir(), Options{Validate: func(context.Context, string, JobInput) error { return tc.validate }})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.edit(testOwner, func(w *workspace) error {
				a := &Schedule{ID: "once", Title: "Summary", Outcome: "Summarise", Bot: "fern", Cadence: CadenceOnce, Date: due.Format(time.DateOnly), Time: due.Format(clockLayout), Timezone: "UTC", Next: due}
				if tc.last != nil {
					w.Jobs[tc.last.ID] = tc.last
					a.Last = tc.last.ID
				}
				w.Schedules[a.ID] = a
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			s.Tick(t.Context())
			first := *s.state[testOwner].Schedules["once"]
			if first.Status != tc.status || first.Completed.IsZero() || !first.Next.Equal(due) || len(s.state[testOwner].Jobs) != tc.wantJobs {
				t.Fatalf("first run: %+v with %d jobs", first, len(s.state[testOwner].Jobs))
			}
			// Finish any queued run so only Completed can stop a second one.
			if err := s.edit(testOwner, func(w *workspace) error {
				for _, j := range w.Jobs {
					j.State = "delivered"
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			s.Tick(t.Context())
			if err := s.runSchedule(t.Context(), testOwner, "once", false); err != nil {
				t.Fatal(err)
			}
			again := *s.state[testOwner].Schedules["once"]
			if !reflect.DeepEqual(again, first) || len(s.state[testOwner].Jobs) != tc.wantJobs {
				t.Fatalf("completed one-off ran again: %+v with %d jobs", again, len(s.state[testOwner].Jobs))
			}
		})
	}
}

func postSchedule(t *testing.T, s *Service, path, body string) (int, []byte) {
	t.Helper()
	w := httptest.NewRecorder()
	s.Serve(w, httptest.NewRequest(http.MethodPost, "/v1/hearth/"+path, strings.NewReader(body)), testOwner)
	return w.Code, w.Body.Bytes()
}

func TestOneOffScheduleActions(t *testing.T) {
	s, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	soon := time.Date(now.Year(), now.Month(), now.Day()+7, 12, 0, 0, 0, time.UTC)
	passed := now.Add(-time.Hour).Truncate(time.Minute)
	input := JobInput{Title: "Summary", Outcome: "Summarise", Bot: "fern"}
	once := func(id string, at time.Time) *Schedule {
		return &Schedule{ID: id, JobInput: input, Cadence: CadenceOnce, Date: at.Format(time.DateOnly), Time: at.Format(clockLayout), Timezone: "UTC", Next: at}
	}
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Schedules["done"] = once("done", passed)
		w.Schedules["done"].Completed = passed
		w.Schedules["late"] = once("late", passed)
		w.Schedules["late"].Paused = true
		w.Schedules["soon"] = once("soon", soon)
		w.Schedules["soon"].Paused = true
		w.Schedules["ahead"] = once("ahead", soon)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id, action string
		code       int
		body       string
	}{
		{"done", "resume", http.StatusBadRequest, "this one-off schedule has already run"},
		{"late", "resume", http.StatusBadRequest, errOnceDue.Error()},
		{"soon", "resume", http.StatusOK, `"saved":true`},
		{"done", "run", http.StatusOK, `"saved":true`},
		{"ahead", "run", http.StatusOK, `"saved":true`},
	} {
		code, body := postSchedule(t, s, "schedules/"+tc.id, `{"action":"`+tc.action+`"}`)
		if code != tc.code || !strings.Contains(string(body), tc.body) {
			t.Fatalf("%s %s: %d %s", tc.action, tc.id, code, body)
		}
	}
	w := s.state[testOwner]
	if a := w.Schedules["soon"]; a.Paused || !a.Next.Equal(soon) {
		t.Fatalf("resumed one-off: %+v", a)
	}
	if a := w.Schedules["done"]; !a.Completed.Equal(passed) || !a.Next.Equal(passed) || w.Jobs[a.Last] == nil {
		t.Fatalf("manual run of a completed one-off: %+v", a)
	}
	if a := w.Schedules["ahead"]; !a.Completed.IsZero() || !a.Next.Equal(soon) || w.Jobs[a.Last] == nil {
		t.Fatalf("manual run changed the one-off's own run: %+v", a)
	}
}

func TestLocalOnlyScheduleCopiesRequirement(t *testing.T) {
	s, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	past := now.Add(-time.Hour).Truncate(time.Minute)
	input := JobInput{Title: "Secret analysis", Outcome: "Run locally", Bot: "fern", LocalOnly: true}
	sched := &Schedule{ID: "local-sched", JobInput: input, Cadence: CadenceDaily, Time: "08:00", Timezone: "UTC", Next: past}
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Schedules["local-sched"] = sched
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.runSchedule(t.Context(), testOwner, "local-sched", true); err != nil {
		t.Fatal(err)
	}
	a := s.state[testOwner].Schedules["local-sched"]
	if a == nil || a.Last == "" {
		t.Fatalf("schedule did not create a job: %+v", a)
	}
	j := s.state[testOwner].Jobs[a.Last]
	if j == nil {
		t.Fatalf("schedule ran but job missing: %s", a.Last)
	}
	if !j.LocalOnly {
		t.Fatalf("local-only schedule did not propagate LocalOnly to job: %+v", j)
	}
}

func TestPostScheduleCadenceFields(t *testing.T) {
	s, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	const job = `"title":"Pricing watch","outcome":"Check pricing","bot":"pip","team":"team-1","formats":["md"],"context":"","time":"07:00","timezone":"Europe/London"`
	soon := time.Now().UTC().AddDate(0, 0, 7).Format(time.DateOnly)
	for _, tc := range []struct {
		name, path, body string
		code             int
		runs             int
	}{
		{name: "preview custom", path: "preview-schedule", body: `{` + job + `,"cadence":"custom","days":[5,1,3]}`, code: http.StatusOK, runs: previewRunCount},
		{name: "preview once", path: "preview-schedule", body: `{` + job + `,"cadence":"once","date":"` + soon + `"}`, code: http.StatusOK, runs: 1},
		{name: "create custom", path: "schedules", body: `{` + job + `,"cadence":"custom","days":[5,1,3]}`, code: http.StatusOK},
		{name: "date on daily", path: "schedules", body: `{` + job + `,"cadence":"daily","date":"` + soon + `"}`, code: http.StatusBadRequest},
		{name: "days as names", path: "preview-schedule", body: `{` + job + `,"cadence":"custom","days":["mon"]}`, code: http.StatusBadRequest},
		{name: "once in the past", path: "schedules", body: `{` + job + `,"cadence":"once","date":"2020-01-01"}`, code: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, body := postSchedule(t, s, tc.path, tc.body)
			if code != tc.code {
				t.Fatalf("got %d %s", code, body)
			}
			if code != http.StatusOK {
				return
			}
			var got SchedulePreview
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatal(err)
			}
			if got.Cadence == CadenceCustom && !slices.Equal(got.Days, []time.Weekday{time.Monday, time.Wednesday, time.Friday}) {
				t.Fatalf("days not sorted: %v", got.Days)
			}
			if tc.path == "schedules" {
				if strings.Contains(string(body), `"runs"`) || !reflect.DeepEqual(*s.state[testOwner].Schedules[got.ID], got.Schedule) {
					t.Fatalf("created schedule: %s", body)
				}
				return
			}
			if len(got.Runs) != tc.runs || !got.Runs[0].Equal(got.Next) || !slices.IsSortedFunc(got.Runs, time.Time.Compare) {
				t.Fatalf("preview runs: %s", body)
			}
		})
	}
}

// historySchedule opens a workspace with a daily schedule due at due, behind a job still working.
func historySchedule(t *testing.T, due time.Time) *Service {
	t.Helper()
	s, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Jobs["active"] = &Job{ID: "active", Bot: "fern", State: "working"}
		w.Schedules["daily"] = &Schedule{ID: "daily", Title: "Summary", Outcome: "Summarise", Bot: "fern", Cadence: CadenceDaily, Time: "08:00", Timezone: "UTC", Next: due, Last: "active"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

func deliverJob(t *testing.T, s *Service, job string) {
	t.Helper()
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Jobs[job].State = "delivered"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestScheduleKeepsARunHistory(t *testing.T) {
	due := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	s := historySchedule(t, due)
	s.Tick(t.Context())
	a := s.state[testOwner].Schedules["daily"]
	if len(a.History) != 1 || a.History[0].Outcome != "Skipped; previous run is still active" || a.History[0].Job != "" || a.History[0].Manual {
		t.Fatalf("the skip was not recorded: %+v", a.History)
	}
	deliverJob(t, s, "active")
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Schedules["daily"].Next = due
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s.Tick(t.Context())
	a = s.state[testOwner].Schedules["daily"]
	queued := a.Last
	if queued == "" || queued == "active" || len(a.History) != 2 || a.History[1].Outcome != "Skipped; previous run is still active" || a.History[0].Outcome != "Queued" || a.History[0].Job != queued || a.History[0].Manual {
		t.Fatalf("the queued run was not recorded newest first: %+v", a.History)
	}
	deliverJob(t, s, queued)
	if err := s.runSchedule(t.Context(), testOwner, "daily", true); err != nil {
		t.Fatal(err)
	}
	a = s.state[testOwner].Schedules["daily"]
	if len(a.History) != 3 || !a.History[0].Manual || a.History[0].Outcome != "Queued" || a.History[0].Job != a.Last {
		t.Fatalf("the manual run was not recorded: %+v", a.History)
	}
}

func TestScheduleHistoryRecordsTheDueTime(t *testing.T) {
	// A tick an hour late still records the occurrence it handled.
	due := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	s := historySchedule(t, due)
	s.Tick(t.Context())
	if got := s.state[testOwner].Schedules["daily"].History; len(got) != 1 || !got[0].At.Equal(due) {
		t.Fatalf("late run recorded at %+v, want %v", got, due)
	}
	deliverJob(t, s, "active")
	before := time.Now().UTC()
	if err := s.runSchedule(t.Context(), testOwner, "daily", true); err != nil {
		t.Fatal(err)
	}
	if got := s.state[testOwner].Schedules["daily"].History[0]; got.At.Before(before) {
		t.Fatalf("manual run recorded at %v, before it was asked for at %v", got.At, before)
	}
}

func TestScheduleHistoryIsOrderedByTime(t *testing.T) {
	// A manual run before the heartbeat reaches an overdue occurrence stays newest.
	due := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	s := historySchedule(t, due)
	deliverJob(t, s, "active")
	if err := s.runSchedule(t.Context(), testOwner, "daily", true); err != nil {
		t.Fatal(err)
	}
	s.Tick(t.Context())
	got := s.state[testOwner].Schedules["daily"].History
	if len(got) != 2 || !got[0].Manual || got[1].Manual || !got[1].At.Equal(due) {
		t.Fatalf("history not newest first by time: %+v", got)
	}
	reopened, err := Open(s.dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if again := reopened.state[testOwner].Schedules["daily"].History; !reflect.DeepEqual(again, got) {
		t.Fatalf("reload changed the order: %+v", again)
	}
	// At the limit an older run drops off rather than a newer one.
	var a Schedule
	for i := range scheduleHistoryLimit {
		a.record(ScheduleRun{At: due.Add(time.Duration(i) * time.Minute), Outcome: "Queued"})
	}
	a.record(ScheduleRun{At: due.Add(-time.Minute), Outcome: "late"})
	if len(a.History) != scheduleHistoryLimit || slices.ContainsFunc(a.History, func(r ScheduleRun) bool { return r.Outcome == "late" }) {
		t.Fatalf("an older run displaced a newer one at the limit: %+v", a.History[len(a.History)-1])
	}
}

func TestScheduleHistoryKeepsTheNewestRuns(t *testing.T) {
	s := historySchedule(t, time.Now().UTC().Add(time.Hour))
	deliverJob(t, s, "active")
	for range scheduleHistoryLimit + 3 {
		if err := s.runSchedule(t.Context(), testOwner, "daily", true); err != nil {
			t.Fatal(err)
		}
		deliverJob(t, s, s.state[testOwner].Schedules["daily"].Last)
	}
	a := s.state[testOwner].Schedules["daily"]
	if len(a.History) != scheduleHistoryLimit || a.History[0].Job != a.Last {
		t.Fatalf("history kept %d runs (newest %q, last job %q), want %d", len(a.History), a.History[0].Job, a.Last, scheduleHistoryLimit)
	}
	for i := 1; i < len(a.History); i++ {
		if a.History[i-1].At.Before(a.History[i].At) {
			t.Fatalf("run %d is older than run %d", i-1, i)
		}
	}
}

func TestScheduleHistoryIsNotClientSettable(t *testing.T) {
	s, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	const job = `"title":"Pricing watch","outcome":"Check pricing","bot":"pip","team":"team-1","cadence":"daily","time":"07:00","timezone":"Europe/London"`
	const forged = `"history":[{"at":"2020-01-01T00:00:00Z","outcome":"Hacked","job":"job-9","manual":true}]`
	code, body := postSchedule(t, s, "schedules", `{`+job+`}`)
	if code != http.StatusOK {
		t.Fatalf("create: %d %s", code, body)
	}
	var created Schedule
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatal(err)
	}
	if a := s.state[testOwner].Schedules[created.ID]; a == nil || len(a.History) != 0 {
		t.Fatalf("a new schedule did not start without history: %+v", a)
	}
	// The API decodes strict request bodies, so a forged history is refused rather than stored.
	if code, body = postSchedule(t, s, "schedules", `{`+job+`,`+forged+`}`); code != http.StatusBadRequest {
		t.Fatalf("create with history: %d %s", code, body)
	}
	if len(s.state[testOwner].Schedules) != 1 {
		t.Fatalf("the forged create stored %d schedules", len(s.state[testOwner].Schedules))
	}
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Schedules[created.ID].History = []ScheduleRun{{At: cadenceNow, Outcome: "Queued", Job: "job-1"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if code, body = postSchedule(t, s, "schedules/"+created.ID, `{"action":"pause",`+forged+`}`); code != http.StatusBadRequest {
		t.Fatalf("edit with history: %d %s", code, body)
	}
	a := s.state[testOwner].Schedules[created.ID]
	if a.Paused || !slices.Equal(a.History, []ScheduleRun{{At: cadenceNow, Outcome: "Queued", Job: "job-1"}}) {
		t.Fatalf("the edit changed the stored history: %+v", a)
	}
}

// memWorkspaceStore is a WorkspaceStore with the replicated store's revision check.
type memWorkspaceStore struct {
	records map[string]WorkspaceRecord
}

func (m *memWorkspaceStore) Load(context.Context) (map[string]WorkspaceRecord, error) {
	return maps.Clone(m.records), nil
}

func (m *memWorkspaceStore) Save(_ context.Context, owner string, r WorkspaceRecord) error {
	if r.Revision != m.records[owner].Revision {
		return errors.New("stale revision")
	}
	m.records[owner] = WorkspaceRecord{Revision: r.Revision + 1, Data: r.Data}
	return nil
}

// preCadenceWorkspace predates the schedule date, days and completion fields.
const preCadenceWorkspace = `{"jobs":{},"artifacts":{},"deliveries":{},"schedules":{"morning":{"id":"morning","title":"Morning notes","outcome":"Summarise yesterday's notes","bot":"fern","team":"team-1","formats":["md"],"context":"","cadence":"daily","time":"08:00","timezone":"Europe/London","paused":false,"next":"2026-12-10T08:00:00Z","last":"job-1","status":"Queued"}},"monitors":{},"notes":{},"prefs":{"sound":false,"checksPaused":false,"quietStart":"","quietEnd":"","timezone":"UTC"},"sample":"healthy"}`

func TestScheduleDecodesPreCadenceRecord(t *testing.T) {
	store := &memWorkspaceStore{records: map[string]WorkspaceRecord{testOwner: {Revision: 7, Data: []byte(preCadenceWorkspace)}}}
	s, err := OpenReplicated(t.TempDir(), Options{}, store)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	a := s.state[testOwner].Schedules["morning"]
	if a == nil || a.Cadence != CadenceDaily || a.Date != "" || a.Days != nil || !a.Completed.IsZero() {
		t.Fatalf("decoded %+v", a)
	}
	if next, err := nextTime(*a, cadenceNow); err != nil || !next.Equal(a.Next) {
		t.Fatalf("next run %v, %v; want %v", next, err, a.Next)
	}
	if err := s.edit(testOwner, func(w *workspace) error { w.Notes["saved"] = "yes"; return nil }); err != nil {
		t.Fatal(err)
	}
	saved := store.records[testOwner]
	if saved.Revision != 8 {
		t.Fatalf("revision %d, want 8", saved.Revision)
	}
	var before, after struct {
		Schedules map[string]any `json:"schedules"`
	}
	if err := json.Unmarshal([]byte(preCadenceWorkspace), &before); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(saved.Data, &after); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(after.Schedules, before.Schedules) {
		t.Fatalf("schedule changed on save:\n%s", saved.Data)
	}
}

func TestScheduleSnapshotFollowsLatestJob(t *testing.T) {
	s, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ state, status string }{
		{"queued", "Queued"}, {"admitted", "Queued"}, {"working", "Running"},
		{"waiting", "Needs approval"}, {"delivered", "Finished"}, {"failed", "Failed"},
		{"cancelled", "Stopped"}, {"denied", "Stopped"}, {"uncertain", "Outcome uncertain"},
	} {
		t.Run(tc.state, func(t *testing.T) {
			if err := s.edit(testOwner, func(w *workspace) error {
				w.Schedules["once"] = &Schedule{ID: "once", Cadence: CadenceOnce, Completed: time.Now().UTC(), Next: time.Now().Add(-time.Hour), Last: "job", Status: "Queued"}
				w.Jobs["job"] = &Job{ID: "job", Origin: "schedule:once", State: tc.state}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			s.Serve(w, httptest.NewRequest(http.MethodGet, "/v1/hearth", nil).WithContext(t.Context()), testOwner)
			var snap Snapshot
			if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
				t.Fatal(err)
			}
			if len(snap.Schedules) != 1 || snap.Schedules[0].Status != tc.status || !snap.Schedules[0].Next.IsZero() {
				t.Fatalf("stale one-off status: %+v", snap.Schedules)
			}
		})
	}
}

func TestScheduleSnapshotKeepsLatestDispatchOutcome(t *testing.T) {
	s, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"missing", "working", "delivered"} {
		t.Run(state, func(t *testing.T) {
			const skipped = "Skipped; previous run is still active"
			if err := s.edit(testOwner, func(w *workspace) error {
				w.Schedules["daily"] = &Schedule{ID: "daily", Last: "old", Status: skipped, History: []ScheduleRun{{Outcome: skipped}}}
				delete(w.Jobs, "old")
				if state != "missing" {
					w.Jobs["old"] = &Job{ID: "old", Origin: "schedule:daily", State: state}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			s.Serve(w, httptest.NewRequest(http.MethodGet, "/v1/hearth", nil).WithContext(t.Context()), testOwner)
			var snap Snapshot
			if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
				t.Fatal(err)
			}
			if snap.Schedules[0].Status != skipped {
				t.Fatalf("older job hid latest dispatch: %+v", snap.Schedules[0])
			}
		})
	}
}
