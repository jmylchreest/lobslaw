package hearth

import (
	"context"
	"strings"
	"time"
)

// SampleOptions is only used by the isolated preview server. It never sends
// requests to a model or external system.
func SampleOptions() Options {
	return Options{Sample: true, MonitorWrites: true, Validate: func(_ context.Context, _ string, j JobInput) error {
		switch j.Bot {
		case "fern", "pip", "bracken":
			return nil
		}
		return errNotFound
	},
		Submit: func(context.Context, string, Job) error { return nil },
		Read: func(_ context.Context, _ string, j Job) (Outcome, error) {
			if strings.Contains(j.Outcome, "[sample approval]") && j.Task != "sample-approved" {
				return Outcome{State: "waiting", Task: "sample"}, nil
			}
			if time.Since(j.Created) < 4*time.Second {
				return Outcome{State: "working", Task: j.Task}, nil
			}
			text := "This result was produced by the preview worker.\n\n## What you asked for\n\n" + strings.ReplaceAll(j.Outcome, "[sample approval]", "") + "\n\n## What I found\n\n- The sample support queue is up to date.\n- A reporting check is ready for review.\n\n## Next step\n\nRead the report or send it back with a note."
			if j.Base > 0 {
				text = "## Requested changes\n\n" + j.Outcome + "\n\n## Revised findings\n\n- Added a named next step for the reporting check.\n- Kept the original reading available in version history."
			}
			return Outcome{State: "done", Text: text}, nil
		},
		ShareAccount: func(owner string) bool { return owner == "user:reviewer" || owner == "user:james" }}
}

func (s *Service) seed(owner string) {
	s.mu.Lock()
	exists := s.state[owner] != nil
	s.mu.Unlock()
	if exists || owner != "user:james" {
		return
	}
	_ = s.edit(owner, func(w *workspace) error {
		if len(w.Jobs) > 0 {
			return nil
		}
		now := time.Now().UTC()
		job := Job{ID: "support-report", Title: "What people keep asking us", Outcome: "Summarise the support queue", Bot: "pip", Team: "hollow", Formats: []string{"pdf", "csv"}, Created: now.Add(-48 * time.Minute), Ended: now.Add(-30 * time.Minute), State: "delivered", Artifact: "support-report", Delivery: "support-report"}
		text := "I read the example support queue. Three questions kept coming back.\n\n## Is it still working?\n\nPeople want to tell a slow job from a stalled one. Show the current step and when it last changed.\n\n## Where did that number come from?\n\nPut the source beside each figure so someone else can verify it.\n\n## Can I get it back?\n\nKeep finished work in All artifacts, separate from chat and Inbox read state."
		v := Version{Number: 1, Text: text, Date: now.Add(-30 * time.Minute), Job: job.ID}
		for _, format := range job.Formats {
			b, _ := renderFile(job.Title, v, format)
			v.Files = append(v.Files, File{Name: "support-report." + format, Format: format, Size: len(b)})
		}
		w.Artifacts[job.ID] = &Artifact{ID: job.ID, Title: job.Title, Team: job.Team, Bot: job.Bot, Versions: []Version{v}}
		w.Jobs[job.ID] = &job
		addDelivery(w, Delivery{ID: job.ID, Title: job.Title, Kind: "result", Bot: "pip", Team: "hollow", Date: v.Date, Artifact: job.ID, Version: 1, Job: job.ID})
		addDelivery(w, Delivery{ID: "morning-note", Title: "Your morning brief", Kind: "update", Bot: "bracken", Team: "hollow", Date: now.Add(-42 * time.Minute), Text: "The workshop is ready. Pip left a finished report, and Fern has one request for you.\n\n[Talk with Bracken in the main chat](/coordinator) if you want the team to look into anything else."})
		w.Jobs["pricing-scan"] = &Job{ID: "pricing-scan", Bot: "fern", Team: "hollow", Title: "Competitor pricing scan", Outcome: "Check the last source [sample approval]", Formats: []string{"pdf"}, Created: now.Add(-10 * time.Minute), State: "waiting", Task: "sample"}
		numberJobs(w)
		return nil
	})
}
