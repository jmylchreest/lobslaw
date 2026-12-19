package readiness

import (
	"slices"
	"strings"
	"time"

	"github.com/jmylchreest/lobslaw/internal/memory"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// Decision is the outcome of one evaluation; Eligible is true only with no holds and no unknown evidence.
type Decision struct {
	Eligible bool
	Holds    []HoldReason
	Releases []ReleaseReason
	Unknown  []Source
}

// HoldStrings returns the holds as stored strings.
func (d Decision) HoldStrings() []string { return Strings(d.Holds) }

// ReleaseStrings returns the releases as stored strings.
func (d Decision) ReleaseStrings() []string { return Strings(d.Releases) }

// UnknownStrings returns the unknown sources as stored strings.
func (d Decision) UnknownStrings() []string { return Strings(d.Unknown) }

type evaluation struct {
	policy   Policy
	snap     Snapshot
	now      time.Time
	holds    []HoldReason
	releases []ReleaseReason
	unknown  []Source
	// baseline is the newest head-complete receipt time for this pull request; hasBaseline says it exists.
	baseline    time.Time
	hasBaseline bool
}

// Evaluate is pure and holds on unknown, truncated or stale evidence; planned lists this head's slice IDs, and the head is reviewed only when each has a COMPLETE receipt for exactly this key.
func Evaluate(policy Policy, snap Snapshot, obs *lobslawv1.ReviewObservation, receipts []*lobslawv1.ReviewReceipt, planned []string, now time.Time) Decision {
	e := evaluation{policy: policy, snap: snap, now: now}
	if !e.usable() {
		return e.decision()
	}
	e.open()
	e.draft()
	e.author()
	e.observed(obs)
	rerequested := e.receipts(receipts, planned)
	e.followUp(rerequested)
	e.checks()
	e.stack()
	e.gaps()
	return e.decision()
}

func (e *evaluation) hold(r HoldReason) {
	if !slices.Contains(e.holds, r) {
		e.holds = append(e.holds, r)
	}
}

func (e *evaluation) release(r ReleaseReason) {
	if !slices.Contains(e.releases, r) {
		e.releases = append(e.releases, r)
	}
}

func (e *evaluation) unknownSource(s Source) {
	e.hold(HoldUnknownEvidence)
	if !slices.Contains(e.unknown, s) {
		e.unknown = append(e.unknown, s)
	}
}

func (e *evaluation) decision() Decision {
	order := func(list []HoldReason) func(a, b HoldReason) int {
		return func(a, b HoldReason) int { return slices.Index(list, a) - slices.Index(list, b) }
	}
	slices.SortFunc(e.holds, order(allHolds))
	slices.SortFunc(e.releases, func(a, b ReleaseReason) int { return slices.Index(allReleases, a) - slices.Index(allReleases, b) })
	slices.Sort(e.unknown)
	return Decision{Eligible: len(e.holds) == 0, Holds: e.holds, Releases: e.releases, Unknown: e.unknown}
}

// usable reports whether the snapshot is a current view of its key; otherwise only that fact is decided.
func (e *evaluation) usable() bool {
	key := e.snap.Key
	if e.snap.Stale || e.snap.HeadSHA != key.HeadSHA || e.snap.BaseSHA != key.BaseSHA {
		e.hold(HoldStaleSnapshot)
		return false
	}
	if _, bad := e.snap.gap(SourcePullRequest); bad || key.HeadSHA == "" {
		e.unknownSource(SourcePullRequest)
		return false
	}
	return true
}

// open holds on a closed pull request at either read, and treats a missing state as unknown evidence.
func (e *evaluation) open() {
	for _, read := range [...]struct {
		state  Tri
		source Source
	}{{e.snap.Open, SourcePullRequest}, {e.snap.RecheckOpen, SourceRecheck}} {
		switch read.state {
		case TriFalse:
			e.hold(HoldNotOpen)
		case TriUnknown:
			e.unknownSource(read.source)
		}
	}
}

func (e *evaluation) draft() {
	switch e.snap.Draft {
	case TriTrue:
		e.hold(HoldDraft)
	case TriUnknown:
		e.hold(HoldDraftUnknown)
	}
}

func (e *evaluation) author() {
	switch {
	case e.snap.Author == "":
		e.unknownSource(SourceAuthor)
	case strings.EqualFold(e.snap.Author, e.policy.ReviewerLogin) &&
		!slices.Contains(e.policy.OwnAuthorRepositories, strings.ToLower(e.snap.Key.Repository)):
		e.hold(HoldOwnAuthor)
	}
}

// observed measures the quiet period from the first-seen time only, never from the pull request's update time.
func (e *evaluation) observed(obs *lobslawv1.ReviewObservation) {
	if obs == nil || memory.ReviewKeyOf(obs) != e.snap.Key || obs.GetFirstSeenAt().CheckValid() != nil || obs.GetFirstSeenAt().AsTime().IsZero() {
		e.hold(HoldNotObserved)
		return
	}
	if first := obs.GetFirstSeenAt().AsTime(); e.now.Before(first) || e.now.Sub(first) < e.policy.QuietPeriod {
		e.hold(HoldQuietPeriod)
	}
}

// gaps turns unread or truncated sources into holds; a source only matters when a decision depends on it.
func (e *evaluation) gaps() {
	for _, g := range e.snap.Gaps {
		if !e.material(g.Source) {
			continue
		}
		if g.Truncated {
			e.hold(HoldTruncated)
		} else {
			e.unknownSource(g.Source)
		}
	}
}

func (e *evaluation) material(s Source) bool {
	switch s {
	case SourceReviews, SourceComments, SourceTimeline:
		return e.hasBaseline
	case SourceBase:
		return e.snap.stacked()
	}
	return true
}
