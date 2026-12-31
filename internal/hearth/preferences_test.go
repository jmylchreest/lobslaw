package hearth

import (
	"net/http"
	"testing"
)

// Two people changing different preferences must both keep their change.
func TestPreferencesChangeOnlyWhatIsSent(t *testing.T) {
	s := timezoneService(t)
	steps := []struct {
		name, body string
		code       int
		want       Preferences
	}{
		{"everything", `{"sound":true,"quietStart":"22:00","quietEnd":"07:00","timezone":"UTC"}`, http.StatusOK, Preferences{Sound: true, QuietStart: "22:00", QuietEnd: "07:00", Timezone: "UTC"}},
		{"zone alone", `{"timezone":"Europe/London"}`, http.StatusOK, Preferences{Sound: true, QuietStart: "22:00", QuietEnd: "07:00", Timezone: "Europe/London"}},
		{"sound alone", `{"sound":false}`, http.StatusOK, Preferences{QuietStart: "22:00", QuietEnd: "07:00", Timezone: "Europe/London"}},
		{"one quiet time", `{"quietEnd":"08:00"}`, http.StatusOK, Preferences{QuietStart: "22:00", QuietEnd: "08:00", Timezone: "Europe/London"}},
		{"quiet time that matches the saved one", `{"quietStart":"08:00"}`, http.StatusBadRequest, Preferences{QuietStart: "22:00", QuietEnd: "08:00", Timezone: "Europe/London"}},
		{"half cleared", `{"sound":true,"quietStart":""}`, http.StatusBadRequest, Preferences{QuietStart: "22:00", QuietEnd: "08:00", Timezone: "Europe/London"}},
		{"cleared", `{"quietStart":"","quietEnd":""}`, http.StatusOK, Preferences{Timezone: "Europe/London"}},
		{"unknown zone", `{"timezone":"Mars/Olympus"}`, http.StatusBadRequest, Preferences{Timezone: "Europe/London"}},
		{"source checks are paused elsewhere", `{"checksPaused":true}`, http.StatusOK, Preferences{Timezone: "Europe/London"}},
	}
	for _, step := range steps {
		if code, body := postHearth(t, s, "preferences", step.body); code != step.code {
			t.Fatalf("%s: %d %s", step.name, code, body)
		}
		if snap, body := timezoneSnapshot(t, s, testOwner); snap.Prefs != step.want {
			t.Fatalf("%s: %s", step.name, body)
		}
	}
}

// Pages from before "preferences" send everything and expect it all to be replaced.
func TestSettingsReplaceEveryPreference(t *testing.T) {
	s := timezoneService(t)
	steps := []struct {
		name, path, body string
		code             int
		want             Preferences
	}{
		{"everything", "settings", `{"sound":true,"quietStart":"22:00","quietEnd":"07:00","timezone":"Europe/London"}`, http.StatusOK, Preferences{Sound: true, QuietStart: "22:00", QuietEnd: "07:00", Timezone: "Europe/London"}},
		{"checks paused", "heartbeat", `{"paused":true}`, http.StatusOK, Preferences{Sound: true, QuietStart: "22:00", QuietEnd: "07:00", Timezone: "Europe/London", ChecksPaused: true}},
		{"left out", "settings", `{"timezone":"UTC"}`, http.StatusOK, Preferences{Timezone: "UTC", ChecksPaused: true}},
		{"half a quiet time", "settings", `{"quietStart":"22:00","timezone":"UTC"}`, http.StatusBadRequest, Preferences{Timezone: "UTC", ChecksPaused: true}},
	}
	for _, step := range steps {
		if code, body := postHearth(t, s, step.path, step.body); code != step.code {
			t.Fatalf("%s: %d %s", step.name, code, body)
		}
		if snap, body := timezoneSnapshot(t, s, testOwner); snap.Prefs != step.want {
			t.Fatalf("%s: %s", step.name, body)
		}
	}
}
