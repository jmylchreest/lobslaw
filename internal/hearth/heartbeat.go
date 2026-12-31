package hearth

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"
	_ "time/tzdata"
)

const Interval = 3 * time.Second

const (
	quickInterval = 30 * time.Second
	weeklyDay     = time.Monday
	// Today plus two weeks, so a one-weekday schedule still finds a run when next week's slot is in a DST gap.
	scheduleSearchDays = 15
	clockLayout        = "15:04"
	previewRunCount    = 4
	onceMaxLead        = 366 * 24 * time.Hour
)

var (
	errNoCadence = errors.New("choose a schedule cadence")
	// errOnceDue tells a one-off schedule whose time has passed from an invalid one.
	errOnceDue = errors.New("this one-off schedule's time has passed")
)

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
		// Dated here, as a request refused for want of room saves nothing.
		for _, receipt := range w.JobReceipts {
			if orphaned(w, receipt) {
				_ = s.edit(owner, func(w *workspace) error { tidyReceipts(w, now); return nil })
				break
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
			if !schedule.Paused && schedule.Completed.IsZero() && !schedule.Next.After(now) {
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
	for owner := range s.progress {
		s.pruneProgress(owner, s.state[owner], s.last)
	}
	s.mu.Unlock()
}
func (c Cadence) valid() bool {
	switch c {
	case CadenceQuick, CadenceDaily, CadenceWeekdays, CadenceWeekly, CadenceOnce, CadenceCustom:
		return true
	}
	return false
}

// normaliseSchedule checks a cadence's fields, rejects unused ones and sorts custom days canonically.
func normaliseSchedule(a *Schedule, now time.Time) error {
	if !a.Cadence.valid() {
		return errNoCadence
	}
	if a.Date != "" && a.Cadence != CadenceOnce {
		return errors.New("a date applies only to a one-off schedule")
	}
	if len(a.Days) > 0 && a.Cadence != CadenceCustom {
		return errors.New("days apply only to a custom schedule")
	}
	switch a.Cadence {
	case CadenceCustom:
		if len(a.Days) == 0 {
			return errors.New("choose at least one day")
		}
		for _, d := range a.Days {
			if d < time.Sunday || d > time.Saturday {
				return errors.New("choose days from Sunday to Saturday")
			}
		}
		slices.Sort(a.Days)
		for i := 1; i < len(a.Days); i++ {
			if a.Days[i] == a.Days[i-1] {
				return errors.New("choose each day once")
			}
		}
	case CadenceOnce:
		l, at, err := scheduleClock(*a)
		if err != nil {
			return err
		}
		n, err := onceAt(a.Date, at, l)
		if err != nil {
			return err
		}
		if !n.After(now) {
			return errors.New("choose a date and time in the future")
		}
		if n.After(now.Add(onceMaxLead)) {
			return errors.New("choose a date within a year")
		}
	}
	return nil
}

func scheduleClock(a Schedule) (*time.Location, time.Time, error) {
	l, err := workspaceLocation(a.Timezone)
	if err != nil {
		return nil, time.Time{}, errors.New("choose an IANA timezone, such as UTC or Europe/London")
	}
	at, err := time.Parse(clockLayout, a.Time)
	if err != nil {
		return nil, time.Time{}, errors.New("choose a time of day")
	}
	return l, at, nil
}

// onceAt is a one-off run's instant on date in l; a wall clock in a DST gap is rejected.
func onceAt(date string, at time.Time, l *time.Location) (time.Time, error) {
	d, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return time.Time{}, errors.New("choose a date")
	}
	n := time.Date(d.Year(), d.Month(), d.Day(), at.Hour(), at.Minute(), 0, 0, l)
	if n.Hour() != at.Hour() || n.Minute() != at.Minute() {
		return time.Time{}, fmt.Errorf("that time does not exist on that date in %s; choose another time", l)
	}
	return n, nil
}

func nextTime(a Schedule, after time.Time) (time.Time, error) {
	if !a.Cadence.valid() {
		return time.Time{}, errNoCadence
	}
	if a.Cadence == CadenceQuick {
		return after.Add(quickInterval), nil
	}
	l, at, err := scheduleClock(a)
	if err != nil {
		return time.Time{}, err
	}
	if a.Cadence == CadenceOnce {
		n, err := onceAt(a.Date, at, l)
		if err != nil {
			return time.Time{}, err
		}
		if !n.After(after) {
			return time.Time{}, errOnceDue
		}
		return n.UTC(), nil
	}
	local := after.In(l)
	for i := range scheduleSearchDays {
		d := local.AddDate(0, 0, i)
		switch wd := d.Weekday(); a.Cadence {
		case CadenceWeekdays:
			if wd == time.Saturday || wd == time.Sunday {
				continue
			}
		case CadenceWeekly:
			if wd != weeklyDay {
				continue
			}
		case CadenceCustom:
			if !slices.Contains(a.Days, wd) {
				continue
			}
		}
		n := time.Date(d.Year(), d.Month(), d.Day(), at.Hour(), at.Minute(), 0, 0, l)
		if n.Hour() == at.Hour() && n.Minute() == at.Minute() && n.After(after) {
			return n.UTC(), nil
		}
	}
	return time.Time{}, errors.New("no matching date")
}

// previewRuns chains nextTime from now: previewRunCount runs, or a one-off's single run.
func previewRuns(a Schedule, now time.Time) ([]time.Time, error) {
	count := previewRunCount
	if a.Cadence == CadenceOnce {
		count = 1
	}
	runs := make([]time.Time, 0, count)
	for after := now; len(runs) < count; {
		n, err := nextTime(a, after)
		if err != nil {
			return nil, err
		}
		runs = append(runs, n)
		after = n
	}
	return runs, nil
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
		if !manual && (a.Paused || !a.Completed.IsZero() || a.Next.After(now)) {
			return nil
		}
		// An automatic run is recorded at the occurrence it handles, however late the tick; a manual one when asked.
		at := now
		if !manual {
			at = a.Next
		}
		if validation != nil {
			if manual {
				return validation
			}
			a.Status = "Cannot dispatch: assigned hob is unavailable"
			a.record(ScheduleRun{At: at, Outcome: a.Status, Manual: manual})
		} else if old := w.Jobs[a.Last]; old != nil && !terminal(old.State) {
			if manual {
				return errConflict
			}
			a.Status = "Skipped; previous run is still active"
			a.record(ScheduleRun{At: at, Outcome: a.Status, Manual: manual})
		} else {
			j := Job{ID: newID(), JobInput: a.JobInput, Created: now, State: "queued", Origin: "schedule:" + id, OwnerWritten: true}
			if err := queue(w, j); err != nil {
				if manual {
					return err
				}
				a.Status = "Skipped; job limit reached"
				a.record(ScheduleRun{At: at, Outcome: a.Status, Manual: manual})
			} else {
				a.Last = j.ID
				a.Status = "Queued"
				a.record(ScheduleRun{At: at, Outcome: a.Status, Job: j.ID, Manual: manual})
			}
		}
		if !manual && a.Cadence == CadenceOnce {
			// Whatever happened, a one-off schedule never runs again.
			a.Completed = now
			return nil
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
