package calendar

import "testing"

func TestAgendaReason(t *testing.T) {
	work := CalendarEntry{Nickname: "Work"}
	for _, tc := range []struct {
		name   string
		agenda AgendaResult
		want   AgendaReason
	}{
		{"complete", AgendaResult{Complete: true, Calendars: []CalendarEvents{{Calendar: work}}}, ""},
		{"no calendars selected", AgendaResult{Calendars: []CalendarEvents{}, Warning: noCalendarsWarning}, AgendaNoCalendars},
		{"one calendar failed", AgendaResult{Calendars: []CalendarEvents{{Calendar: work}, {Calendar: CalendarEntry{Nickname: "Home"}, Error: "offline"}}}, AgendaPartial},
		// Truncation is incomplete but not a failure, so the reason stays empty.
		{"truncated", AgendaResult{Calendars: []CalendarEvents{{Calendar: work, Truncated: true}}, Warning: "Calendar limit reached; results incomplete."}, ""},
	} {
		if got := agendaReason(tc.agenda); got != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
