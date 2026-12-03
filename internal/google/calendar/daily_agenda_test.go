package calendar

import (
	"testing"
	"time"
)

func TestDailyAgendaUsesCalendarDayAcrossDST(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	start, end := agendaDay(time.Date(2026, 3, 8, 16, 0, 0, 0, time.UTC), zone)
	if start.Hour() != 0 || end.Hour() != 0 || end.Day() != 9 || end.Sub(start) != 23*time.Hour {
		t.Fatalf("wrong day window: %v to %v", start, end)
	}
}

func TestDailyAgendaOrdersRepeatedHourByInstant(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	agenda := briefEvents(AgendaResult{Calendars: []CalendarEvents{{Events: []Event{
		{Title: "Second occurrence", Start: EventTime{DateTime: "2026-11-01T01:15:00-05:00"}},
		{Title: "First occurrence", Start: EventTime{DateTime: "2026-11-01T01:30:00-04:00"}},
		{Title: "All day", Start: EventTime{Date: "2026-11-01"}},
	}}}}, zone)
	if len(agenda.Events) != 3 || agenda.Events[0].Title != "All day" || agenda.Events[1].Title != "First occurrence" || agenda.Events[2].Title != "Second occurrence" {
		t.Fatalf("wrong fall-back order: %+v", agenda.Events)
	}
}

func TestDailyAgendaFiltersCancelledEventsAndUntrustedLinks(t *testing.T) {
	got := briefEvents(AgendaResult{Complete: false, Calendars: []CalendarEvents{{
		Calendar: CalendarEntry{Nickname: "Work"}, Events: []Event{
			{Title: "Prep", Start: EventTime{DateTime: "2026-12-03T12:00:00+01:00"}, Link: "https://calendar.google.com/calendar/event?eid=123"},
			{Title: "Gone", Start: EventTime{Date: "2026-12-03"}, Status: "cancelled"},
			{Title: "Workshop", Start: EventTime{Date: "2026-12-03"}, Link: "https://calendar.google.com.attacker.example/"},
		},
	}}}, time.UTC)
	if got.Complete || len(got.Events) != 2 || got.Events[0].Title != "Workshop" || got.Events[0].Link != "" || got.Events[1].Start != "2026-12-03T11:00:00Z" || got.Events[1].Link == "" {
		t.Fatalf("unexpected agenda projection: %+v", got)
	}
}
