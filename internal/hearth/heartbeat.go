package hearth

import (
	"context"
	"errors"
	"maps"
	"time"
	_ "time/tzdata"
)

const Interval = 3 * time.Second

func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(Interval)
	defer t.Stop()
	for {
		s.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
func (s *Service) Tick(ctx context.Context) {
	if !s.cycle.TryLock() {
		return
	}
	defer s.cycle.Unlock()
	if err := s.ready(ctx); err != nil {
		return
	}
	s.mu.Lock()
	snap := maps.Clone(s.state)
	s.mu.Unlock()
	now := time.Now().UTC()
	for owner, w := range snap {
		if s.opts.Sample {
			for _, chat := range w.Chat {
				if chat.State == "running" {
					s.advanceSampleChat(ctx, owner, *chat, now)
				}
			}
		}
		for _, j := range w.Jobs {
			if ctx.Err() != nil {
				return
			}
			if !terminal(j.State) {
				s.stepJob(ctx, owner, *j)
			}
		}
		for _, schedule := range w.Schedules {
			if ctx.Err() != nil {
				return
			}
			if !schedule.Paused && !schedule.Next.After(now) {
				_ = s.runSchedule(ctx, owner, schedule.ID, false)
			}
		}
		for _, m := range w.Monitors {
			if ctx.Err() != nil {
				return
			}
			if !w.Prefs.ChecksPaused && !m.Paused && !m.Next.After(now) {
				_ = s.check(ctx, owner, m.ID, false)
			}
		}
	}
	s.mu.Lock()
	s.last = time.Now().UTC()
	s.mu.Unlock()
}
func nextTime(a Schedule, after time.Time) (time.Time, error) {
	if a.Cadence == "quick" {
		return after.Add(30 * time.Second), nil
	}
	if a.Cadence != "daily" && a.Cadence != "weekdays" && a.Cadence != "weekly" {
		return time.Time{}, errors.New("choose a schedule cadence")
	}
	l, err := time.LoadLocation(a.Timezone)
	if err != nil || a.Timezone == "Local" || a.Timezone == "" {
		return time.Time{}, errors.New("choose an IANA timezone, such as UTC or Europe/London")
	}
	at, err := time.Parse("15:04", a.Time)
	if err != nil {
		return time.Time{}, errors.New("choose a time of day")
	}
	local := after.In(l)
	for i := range 8 {
		d := local.AddDate(0, 0, i)
		if a.Cadence == "weekdays" && (d.Weekday() == time.Saturday || d.Weekday() == time.Sunday) {
			continue
		}
		if a.Cadence == "weekly" && d.Weekday() != time.Monday {
			continue
		}
		n := time.Date(d.Year(), d.Month(), d.Day(), at.Hour(), at.Minute(), 0, 0, l)
		if n.Hour() == at.Hour() && n.Minute() == at.Minute() && n.After(after) {
			return n.UTC(), nil
		}
	}
	return time.Time{}, errors.New("no matching date")
}
func (s *Service) runSchedule(ctx context.Context, owner, id string, manual bool) error {
	s.mu.Lock()
	w := s.state[owner]
	var in JobInput
	if w != nil && w.Schedules[id] != nil {
		in = w.Schedules[id].JobInput
	}
	s.mu.Unlock()
	if in.Bot == "" {
		return errNotFound
	}
	validation := s.validateJob(ctx, owner, in)
	return s.edit(owner, func(w *workspace) error {
		a := w.Schedules[id]
		if a == nil {
			return errNotFound
		}
		now := time.Now().UTC()
		if !manual && (a.Paused || a.Next.After(now)) {
			return nil
		}
		if validation != nil {
			if manual {
				return validation
			}
			a.Status = "Cannot dispatch: assigned hob is unavailable"
		} else if old := w.Jobs[a.Last]; old != nil && !terminal(old.State) {
			if manual {
				return errConflict
			}
			a.Status = "Skipped; previous run is still active"
		} else {
			j := Job{ID: newID(), JobInput: a.JobInput, Created: now, State: "queued", Origin: "schedule:" + id}
			if err := queue(w, j); err != nil {
				if manual {
					return err
				}
				a.Status = "Skipped; job limit reached"
			} else {
				a.Last = j.ID
				a.Status = "Queued"
			}
		}
		if !manual {
			n, err := nextTime(*a, now)
			if err != nil {
				return err
			}
			a.Next = n
		}
		return nil
	})
}
