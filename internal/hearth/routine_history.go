package hearth

import (
	"context"
	"fmt"
	"time"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

// RoutineHistory follows references only inside the authenticated owner's workspace.
func (s *Service) RoutineHistory(ctx context.Context, owner string) ([]types.RoutineHistory, error) {
	if err := s.ready(ctx); err != nil {
		return nil, fmt.Errorf("load routine workspace: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []types.RoutineHistory{}
	w := s.state[owner]
	if owner == "" || w == nil {
		return out, nil
	}
	for _, a := range w.Schedules {
		row := types.RoutineHistory{ID: a.ID, Source: "hearth", Owner: owner, Bot: a.Bot, Team: a.Team, Title: a.Title, Timezone: a.Timezone, Schedule: string(a.Cadence), Paused: a.Paused || !a.Completed.IsZero(), History: []types.RoutineOccurrence{}}
		if !a.Next.IsZero() && !row.Paused {
			row.NextRun = a.Next.UTC().Format(time.RFC3339Nano)
		}
		for _, run := range a.History {
			h := types.RoutineOccurrence{At: run.At.UTC().Format(time.RFC3339Nano), Outcome: run.Outcome, Manual: run.Manual, Job: run.Job, Execution: "unknown", Approval: "unknown", Delivery: "unknown"}
			if job := w.Jobs[run.Job]; job != nil && job.Origin == "schedule:"+a.ID {
				h.Job, h.Task, h.Execution = job.ID, job.Task, job.State
				if delivery := w.Deliveries[job.Delivery]; delivery != nil && delivery.Job == job.ID {
					h.Delivery = "stored in Inbox"
				}
			}
			row.History = append(row.History, h)
		}
		out = append(out, row)
	}
	return out, nil
}
