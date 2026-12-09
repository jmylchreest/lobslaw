package hearth

import (
	"time"

	"github.com/jmylchreest/lobslaw/internal/notify"
)

func (s *Service) Quiet(owner string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.replica != nil && !s.loaded.Load() {
		return true // wait for the saved quiet-hours preferences
	}
	w := s.state[owner]
	if w == nil {
		return false
	}
	p := w.Prefs
	if p.QuietStart == "" || p.QuietEnd == "" {
		return false
	}
	z, err := workspaceLocation(p.Timezone)
	if err != nil {
		return false
	}
	hhmm := now.In(z).Format("15:04")
	if p.QuietStart < p.QuietEnd {
		return hhmm >= p.QuietStart && hhmm < p.QuietEnd
	}
	return hhmm >= p.QuietStart || hhmm < p.QuietEnd
}

func (s *Service) Alerts(owner string, now time.Time) []notify.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.replica != nil && !s.loaded.Load() {
		return nil
	}
	w := s.state[owner]
	if w == nil {
		return nil
	}
	var events []notify.Event
	for _, d := range w.Deliveries {
		if d.Read || d.Archived || now.Sub(d.Date) > 24*time.Hour {
			continue
		}
		body := "There is new work in your Inbox."
		if d.Kind == "reminder" {
			body = "A reminder is due."
		}
		events = append(events, notify.Event{ID: "hearth:" + d.ID, Title: "Hob", Body: body, URL: "/inbox/" + d.ID, At: d.Date})
	}
	return events
}
