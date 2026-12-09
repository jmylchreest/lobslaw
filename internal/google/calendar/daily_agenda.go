package calendar

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"time"
)

type DailyEvent struct {
	Title    string `json:"title"`
	Start    string `json:"start"`
	AllDay   bool   `json:"allDay"`
	Calendar string `json:"calendar"`
	Link     string `json:"link,omitempty"`
}

// AgendaReason says why a daily agenda is empty or incomplete, without matching warning text.
type AgendaReason string

const (
	// AgendaNotConfigured: calendar is not set up on this node.
	AgendaNotConfigured AgendaReason = "not_configured"
	// AgendaNoCalendars: no calendar is selected for the agenda.
	AgendaNoCalendars AgendaReason = "no_calendars"
	// AgendaPartial: at least one selected calendar could not be read.
	AgendaPartial AgendaReason = "partial"
)

type DailyAgenda struct {
	Events   []DailyEvent `json:"events"`
	Complete bool         `json:"complete"`
	Warning  string       `json:"warning,omitempty"`
	Reason   AgendaReason `json:"reason,omitempty"`
	TimeZone string       `json:"timezone"`
}

// NotConfiguredAgenda is the daily agenda of a node without calendar.
func NotConfiguredAgenda() DailyAgenda {
	return DailyAgenda{Events: []DailyEvent{}, Warning: "Calendar isn’t connected on this node.", Reason: AgendaNotConfigured}
}

// agendaReason reads the sources, not the warning, which availability mode and the calendar limit also set.
func agendaReason(agenda AgendaResult) AgendaReason {
	if len(agenda.Calendars) == 0 {
		return AgendaNoCalendars
	}
	for _, c := range agenda.Calendars {
		if c.Error != "" {
			return AgendaPartial
		}
	}
	return ""
}

func agendaDay(now time.Time, location *time.Location) (time.Time, time.Time) {
	local := now.In(location)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, location)
	return start, start.AddDate(0, 0, 1)
}

// agendaLocation reads an empty, invalid or "Local" zone as UTC.
func agendaLocation(timezone string) *time.Location {
	location, err := time.LoadLocation(timezone)
	if err != nil || timezone == "Local" {
		return time.UTC
	}
	return location
}

func (s *Service) DailyAgenda(ctx context.Context, now time.Time, timezone string) (DailyAgenda, error) {
	location := agendaLocation(timezone)
	start, end := agendaDay(now, location)
	agenda, err := s.Agenda(ctx, start.Format(time.RFC3339), end.Format(time.RFC3339), "agenda")
	if err != nil {
		return DailyAgenda{}, err
	}
	return briefEvents(agenda, location), nil
}

// Keep only what the brief uses. Do not send attendees, account identifiers,
// descriptions, calendar IDs, or upstream error bodies to the card.
func briefEvents(agenda AgendaResult, location *time.Location) DailyAgenda {
	out := DailyAgenda{Events: []DailyEvent{}, Complete: agenda.Complete, Warning: agenda.Warning, Reason: agendaReason(agenda), TimeZone: location.String()}
	type timedEvent struct {
		event DailyEvent
		at    time.Time
	}
	var events []timedEvent
	for _, source := range agenda.Calendars {
		for _, event := range source.Events {
			if event.Status == "cancelled" {
				continue
			}
			item := timedEvent{event: DailyEvent{Title: event.Title, Calendar: source.Calendar.Nickname, Link: calendarSourceURL(event.Link), AllDay: event.Start.Date != "", Start: event.Start.Date}}
			if !item.event.AllDay {
				at, err := time.Parse(time.RFC3339, event.Start.DateTime)
				if err != nil {
					continue
				}
				item.event.Start = at.In(location).Format(time.RFC3339)
				item.at = at
			}
			events = append(events, item)
		}
	}
	slices.SortStableFunc(events, func(a, b timedEvent) int {
		if a.event.AllDay != b.event.AllDay {
			if a.event.AllDay {
				return -1
			}
			return 1
		}
		if a.event.AllDay {
			return strings.Compare(a.event.Start, b.event.Start)
		}
		return a.at.Compare(b.at)
	})
	if len(events) > 20 {
		events, out.Complete, out.Warning = events[:20], false, "Showing the first 20 events."
	}
	for _, event := range events {
		out.Events = append(out.Events, event.event)
	}
	return out
}

func calendarSourceURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Host != "calendar.google.com" && !(u.Host == "www.google.com" && strings.HasPrefix(u.Path, "/calendar/"))) {
		return ""
	}
	return u.String()
}
