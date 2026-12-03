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

type DailyAgenda struct {
	Events   []DailyEvent `json:"events"`
	Complete bool         `json:"complete"`
	Warning  string       `json:"warning,omitempty"`
	TimeZone string       `json:"timezone"`
}

func agendaDay(now time.Time, location *time.Location) (time.Time, time.Time) {
	local := now.In(location)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, location)
	return start, start.AddDate(0, 0, 1)
}

func (s *Service) DailyAgenda(ctx context.Context, now time.Time, timezone string) (DailyAgenda, error) {
	location, err := time.LoadLocation(timezone)
	if err != nil || timezone == "Local" {
		location = time.UTC
	}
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
	out := DailyAgenda{Events: []DailyEvent{}, Complete: agenda.Complete, Warning: agenda.Warning, TimeZone: location.String()}
	type timedEvent struct {
		DailyEvent
		at time.Time
	}
	var events []timedEvent
	for _, source := range agenda.Calendars {
		for _, event := range source.Events {
			if event.Status == "cancelled" {
				continue
			}
			item := timedEvent{DailyEvent: DailyEvent{Title: event.Title, Calendar: source.Calendar.Nickname, Link: calendarSourceURL(event.Link), AllDay: event.Start.Date != "", Start: event.Start.Date}}
			if !item.AllDay {
				at, err := time.Parse(time.RFC3339, event.Start.DateTime)
				if err != nil {
					continue
				}
				item.Start = at.In(location).Format(time.RFC3339)
				item.at = at
			}
			events = append(events, item)
		}
	}
	slices.SortStableFunc(events, func(a, b timedEvent) int {
		if a.AllDay != b.AllDay {
			if a.AllDay {
				return -1
			}
			return 1
		}
		if a.AllDay {
			return strings.Compare(a.Start, b.Start)
		}
		return a.at.Compare(b.at)
	})
	if len(events) > 20 {
		events, out.Complete, out.Warning = events[:20], false, "Showing the first 20 events."
	}
	for _, event := range events {
		out.Events = append(out.Events, event.DailyEvent)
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
