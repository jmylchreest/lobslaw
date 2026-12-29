package hearth

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// ProgressStepMaxRunes bounds a reported step, which is one line of text.
	ProgressStepMaxRunes = 120
	// ProgressPercentMax is the largest percent a hob may report.
	ProgressPercentMax = 100
	// progressLimit is the most live entries kept per owner; the oldest goes first.
	progressLimit = 32
	// progressTTL drops an entry that has not been updated for this long.
	progressTTL = 30 * time.Minute
)

var (
	errProgressStep    = fmt.Errorf("describe the step in one line of up to %d characters", ProgressStepMaxRunes)
	errProgressPercent = fmt.Errorf("percent must be a whole number from 0 to %d", ProgressPercentMax)
	errProgressScope   = errors.New("progress is only for a task or your private conversation")
)

// Progress is a hob's latest self-reported step on one task or private turn, held in memory only.
type Progress struct {
	Task      string    `json:"task,omitempty"` // task approval ID; joins Job.task and InboxItem.task_id
	Turn      string    `json:"turn,omitempty"` // private bot chat turn ID, only when there is no task
	Job       string    `json:"job,omitempty"`  // Hearth job whose Job.Task == Task, filled when the snapshot is built
	Bot       string    `json:"bot"`
	Team      string    `json:"team"`
	Step      string    `json:"step"`
	Percent   *int      `json:"percent,omitempty"`
	LocalOnly bool      `json:"localOnly,omitempty"` // step came from a local-only turn; chat must not show it
	Updated   time.Time `json:"updated"`
}

func (p Progress) key() string {
	if p.Task != "" {
		return "task:" + p.Task
	}
	return "turn:" + p.Turn
}

// ParseProgressPercent reads the optional decimal-string percent argument; empty means not given.
func ParseProgressPercent(raw string) (*int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	p, err := strconv.Atoi(raw)
	if err != nil || p < 0 || p > ProgressPercentMax {
		return nil, errProgressPercent
	}
	return &p, nil
}

// The joiners only shape joining, which emoji and Persian or Indic text need; they cannot reorder or hide text.
const (
	zeroWidthNonJoiner = '\u200C'
	zeroWidthJoiner    = '\u200D'
)

// validProgressStep refuses controls, format characters other than the joiners, and line or paragraph separators.
func validProgressStep(step string) bool {
	if step == "" || utf8.RuneCountInString(step) > ProgressStepMaxRunes {
		return false
	}
	return !strings.ContainsFunc(step, func(r rune) bool {
		if r == zeroWidthNonJoiner || r == zeroWidthJoiner {
			return false
		}
		return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
	})
}

// PostProgress records a hob's latest step; callers pass trusted identity, and a task ID wins over a turn ID.
func (s *Service) PostProgress(ctx context.Context, owner, bot, team, task, turnID, step string, percent *int, localOnly bool) error {
	if err := s.ready(ctx); err != nil {
		return err
	}
	if task == "" && turnID == "" {
		return errProgressScope
	}
	step = strings.TrimSpace(step)
	if !validProgressStep(step) {
		return errProgressStep
	}
	if percent != nil && (*percent < 0 || *percent > ProgressPercentMax) {
		return errProgressPercent
	}
	if err := s.validateJob(ctx, owner, JobInput{Title: "Progress", Outcome: "Report progress", Bot: bot, Team: team, LocalOnly: localOnly}); err != nil {
		return err
	}
	if task != "" {
		turnID = ""
	}
	s.recordProgress(owner, Progress{Task: task, Turn: turnID, Bot: bot, Team: team, Step: step, Percent: percent, LocalOnly: localOnly, Updated: time.Now().UTC()})
	return nil
}

// recordProgress stores a validated entry, replacing the previous one for its task or turn.
func (s *Service) recordProgress(owner string, p Progress) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneProgress(owner, s.state[owner], p.Updated)
	if s.progress == nil {
		s.progress = make(map[string]map[string]Progress)
	}
	entries := s.progress[owner]
	if entries == nil {
		entries = make(map[string]Progress, 1)
		s.progress[owner] = entries
	}
	key := p.key()
	if _, ok := entries[key]; !ok && len(entries) >= progressLimit {
		oldest := ""
		for k, e := range entries {
			if oldest == "" || e.Updated.Before(entries[oldest].Updated) {
				oldest = k
			}
		}
		delete(entries, oldest)
	}
	entries[key] = p
}

// progressJob is the Hearth job a task's progress belongs to, if any.
func progressJob(w *workspace, p Progress) *Job {
	if w == nil || p.Task == "" {
		return nil
	}
	for _, j := range w.Jobs {
		if j.Task == p.Task && j.Bot == p.Bot {
			return j
		}
	}
	return nil
}

// pruneProgress drops expired entries and those whose job finished. Caller holds mu; w may be nil.
func (s *Service) pruneProgress(owner string, w *workspace, now time.Time) {
	entries := s.progress[owner]
	for key, p := range entries {
		if now.Sub(p.Updated) > progressTTL {
			delete(entries, key)
		} else if j := progressJob(w, p); j != nil && terminal(j.State) {
			delete(entries, key)
		}
	}
	if len(entries) == 0 {
		delete(s.progress, owner)
	}
}

// liveProgress is the owner's progress, newest first, with each task's job joined. Caller holds mu.
func (s *Service) liveProgress(owner string, w *workspace, now time.Time) []Progress {
	s.pruneProgress(owner, w, now)
	entries := s.progress[owner]
	if len(entries) == 0 {
		return nil
	}
	out := make([]Progress, 0, len(entries))
	for _, p := range entries {
		if j := progressJob(w, p); j != nil {
			p.Job = j.ID
		}
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b Progress) int {
		return cmp.Or(b.Updated.Compare(a.Updated), cmp.Compare(a.key(), b.key()))
	})
	return out
}
