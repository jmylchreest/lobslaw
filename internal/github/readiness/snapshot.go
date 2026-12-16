package readiness

import (
	"slices"

	"github.com/jmylchreest/lobslaw/internal/github"
	"github.com/jmylchreest/lobslaw/internal/memory"
)

// Tri is a boolean that can be unknown; the zero value is unknown.
type Tri int8

// Tri values.
const (
	TriUnknown Tri = iota
	TriFalse
	TriTrue
)

// Gap records an evidence source that could not be read fully; it is never dropped.
type Gap struct {
	Source    Source
	Truncated bool
}

// BaseState is what is known of the pull request a stacked pull request is based on.
type BaseState struct {
	Found  bool
	Merged bool
	// ReviewedHead is set by the caller from BaseReviewed on the base pull request's own receipts, never by Collect.
	ReviewedHead bool
}

// Snapshot is the evidence for one pinned key; fields of a gapped source are empty and the gap says why.
type Snapshot struct {
	Key     memory.ReviewKey
	HeadSHA string
	BaseSHA string
	Author  string
	Draft   Tri
	// Open and RecheckOpen are the pull request state at the first read and at the final recheck; only an explicit open is true.
	Open               Tri
	RecheckOpen        Tri
	BaseRef            string
	DefaultBranch      string
	RequestedReviewers []string
	Reviews            []github.Review
	Comments           []github.Comment
	CheckRuns          []github.CheckRun
	Statuses           []github.CommitStatus
	Timeline           []github.TimelineEvent
	Base               BaseState
	Stale              bool
	Gaps               []Gap
}

func (s Snapshot) gap(src Source) (Gap, bool) {
	i := slices.IndexFunc(s.Gaps, func(g Gap) bool { return g.Source == src })
	if i < 0 {
		return Gap{}, false
	}
	return s.Gaps[i], true
}

func (s Snapshot) stacked() bool { return s.BaseRef != "" && s.BaseRef != s.DefaultBranch }
