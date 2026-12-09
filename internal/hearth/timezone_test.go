package hearth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func timezoneSnapshot(t *testing.T, s *Service, owner string) (Snapshot, string) {
	t.Helper()
	w := httptest.NewRecorder()
	s.Serve(w, httptest.NewRequest(http.MethodGet, "/v1/hearth", nil), owner)
	var snap Snapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	return snap, w.Body.String()
}

func timezoneService(t *testing.T) *Service {
	t.Helper()
	s, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestWorkspaceLocation(t *testing.T) {
	for _, tc := range []struct {
		zone, want string
		ok         bool
	}{
		{"", defaultTimezone, true},
		{"UTC", "UTC", true},
		{"Europe/London", "Europe/London", true},
		{"Local", "", false},
		{"Mars/Olympus", "", false},
	} {
		l, err := workspaceLocation(tc.zone)
		if (err == nil) != tc.ok || tc.ok && l.String() != tc.want {
			t.Fatalf("workspaceLocation(%q) = %v, %v", tc.zone, l, err)
		}
	}
}

func TestNewWorkspaceHasNoTimezone(t *testing.T) {
	s := timezoneService(t)
	if snap, body := timezoneSnapshot(t, s, testOwner); snap.Prefs.Timezone != "" || !strings.Contains(body, `"timezone":""`) {
		t.Fatalf("owner without a workspace: %s", body)
	}
	if err := s.edit(testOwner, func(w *workspace) error { w.Notes["first"] = "note"; return nil }); err != nil {
		t.Fatal(err)
	}
	if snap, body := timezoneSnapshot(t, s, testOwner); snap.Prefs.Timezone != "" {
		t.Fatalf("new workspace: %s", body)
	}
}

func TestStoredTimezoneIsKept(t *testing.T) {
	for _, tc := range []struct {
		name, record, want string
	}{
		{"saved before this change", `{"prefs":{"sound":false,"checksPaused":false,"quietStart":"","quietEnd":"","timezone":"UTC"}}`, "UTC"},
		{"chosen zone", `{"prefs":{"timezone":"Europe/London"}}`, "Europe/London"},
		{"no prefs at all", `{}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The replicated and local stores both decode into newWorkspace.
			w := newWorkspace()
			if err := json.Unmarshal([]byte(tc.record), w); err != nil {
				t.Fatal(err)
			}
			s := timezoneService(t)
			s.state[testOwner] = w
			if err := s.edit(testOwner, func(w *workspace) error { w.Notes["edited"] = "yes"; return nil }); err != nil {
				t.Fatal(err)
			}
			if snap, body := timezoneSnapshot(t, s, testOwner); snap.Prefs.Timezone != tc.want {
				t.Fatalf("got %s, want timezone %q", body, tc.want)
			}
		})
	}
}

// Reader: quiet hours (Service.Quiet, used for notifications).
func TestQuietHoursWithNoTimezoneFollowUTC(t *testing.T) {
	s := timezoneService(t)
	now := time.Date(2026, 12, 9, 23, 30, 0, 0, time.UTC)
	for _, zone := range []string{"", "UTC"} {
		if err := s.edit(testOwner, func(w *workspace) error {
			w.Prefs = Preferences{Timezone: zone, QuietStart: "22:00", QuietEnd: "07:00"}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if !s.Quiet(testOwner, now) || s.Quiet(testOwner, now.Add(-12*time.Hour)) {
			t.Fatalf("quiet hours with timezone %q do not follow UTC", zone)
		}
	}
}

// Reader: the sample workshop's clock reply.
func TestSampleClockWithNoTimezoneIsUTC(t *testing.T) {
	now := time.Date(2026, 12, 9, 23, 30, 0, 0, time.UTC)
	if got, want := sampleClockReply(now, ""), sampleClockReply(now, "UTC"); got != want {
		t.Fatalf("sample clock with no timezone: %q, want %q", got, want)
	}
}

// Reader: nextTime, which every schedule run, resume and preview goes through.
func TestNextTimeWithNoTimezoneIsUTC(t *testing.T) {
	after := time.Date(2026, 12, 9, 8, 30, 0, 0, time.UTC)
	// Untyped constants compile whether Cadence is a string or its own type.
	for _, a := range []Schedule{{Cadence: "daily", Time: "08:00"}, {Cadence: "weekdays", Time: "08:00"}, {Cadence: "weekly", Time: "08:00"}} {
		unset, err := nextTime(a, after)
		if err != nil {
			t.Fatal(err)
		}
		a.Timezone = "UTC"
		utc, err := nextTime(a, after)
		if err != nil || !unset.Equal(utc) {
			t.Fatalf("%s: unset zone gives %v, UTC gives %v (%v)", a.Cadence, unset, utc, err)
		}
	}
	if _, err := nextTime(Schedule{Cadence: "daily", Time: "08:00", Timezone: "Local"}, after); err == nil {
		t.Fatal("the server's local zone was accepted")
	}
}

func postHearth(t *testing.T, s *Service, path, body string) (int, string) {
	t.Helper()
	w := httptest.NewRecorder()
	s.Serve(w, httptest.NewRequest(http.MethodPost, "/v1/hearth/"+path, strings.NewReader(body)), testOwner)
	return w.Code, w.Body.String()
}

// Readers: preview-schedule, schedule creation, and the heartbeat's run and reschedule.
func TestScheduleWithNoTimezoneRunsOnUTC(t *testing.T) {
	s := timezoneService(t)
	const job = `"title":"Morning notes","outcome":"Summarise","bot":"fern","team":"","formats":["md"],"context":"","cadence":"daily","time":"08:00"`
	want, err := nextTime(Schedule{Cadence: "daily", Time: "08:00", Timezone: "UTC"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"preview-schedule", "schedules"} {
		code, body := postHearth(t, s, path, `{`+job+`,"timezone":""}`)
		var got Schedule
		if err := json.Unmarshal([]byte(body), &got); err != nil || code != http.StatusOK || !got.Next.Equal(want) {
			t.Fatalf("%s: %d %s, want next %v", path, code, body, want)
		}
	}
	if code, body := postHearth(t, s, "schedules", `{`+job+`,"timezone":"Local"}`); code != http.StatusBadRequest {
		t.Fatalf("the server's local zone was accepted: %d %s", code, body)
	}
	var id string
	if err := s.edit(testOwner, func(w *workspace) error {
		for _, a := range w.Schedules {
			id, a.Next = a.ID, time.Now().Add(-time.Minute)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s.Tick(t.Context())
	a := s.state[testOwner].Schedules[id]
	if a.Status != "Queued" || !a.Next.After(time.Now()) || a.Next.UTC().Format("15:04") != "08:00" {
		t.Fatalf("heartbeat run with no timezone: %+v", a)
	}
}

// Reader: saving Settings. Saving with no timezone keeps it unset.
func TestSettingsSaveWithNoTimezone(t *testing.T) {
	s := timezoneService(t)
	save := func(zone string) int {
		code, _ := postHearth(t, s, "settings", `{"sound":true,"checksPaused":false,"quietStart":"22:00","quietEnd":"07:00","timezone":"`+zone+`"}`)
		return code
	}
	if code := save("Local"); code != http.StatusBadRequest {
		t.Fatalf("saving the server's local zone: %d", code)
	}
	for _, zone := range []string{"", "Europe/London"} {
		if code := save(zone); code != http.StatusOK {
			t.Fatalf("saving timezone %q: %d", zone, code)
		}
		if snap, body := timezoneSnapshot(t, s, testOwner); snap.Prefs.Timezone != zone || snap.Prefs.QuietStart != "22:00" {
			t.Fatalf("saved settings: %s", body)
		}
	}
}
