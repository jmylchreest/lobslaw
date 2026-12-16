package readiness

import (
	"slices"
	"strings"
	"time"

	"github.com/jmylchreest/lobslaw/internal/github"
)

const (
	runCompleted = "completed"
	statePending = "pending"
)

var (
	passingConclusions = []string{"success", "neutral", "skipped"}
	failingConclusions = []string{"failure", "timed_out", "action_required", "startup_failure"}
	failingStates      = []string{"failure", "error"}
)

// conclusionCancelled is a cancelled run, which holds only when no newer same-name run exists on the head.
const conclusionCancelled = "cancelled"

func (e *evaluation) required(name string) bool {
	return len(e.policy.RequiredChecks) == 0 || containsFold(e.policy.RequiredChecks, name)
}

// checks holds on pending, failing or unsuperseded cancelled checks, and on a required check that has not reported.
func (e *evaluation) checks() {
	seen := make(map[string]bool, len(e.snap.CheckRuns)+len(e.snap.Statuses))
	for _, run := range e.currentRuns(e.requiredRuns()) {
		seen[strings.ToLower(run.Name)] = true
		e.run(run)
	}
	for _, st := range e.snap.Statuses {
		seen[strings.ToLower(st.Context)] = true
		if e.required(st.Context) {
			e.status(st)
		}
	}
	if _, bad := e.snap.gap(SourceChecks); bad {
		return
	}
	if _, bad := e.snap.gap(SourceStatuses); bad {
		return
	}
	for _, name := range e.policy.RequiredChecks {
		if !seen[strings.ToLower(name)] {
			e.hold(HoldChecksPending)
		}
	}
}

func (e *evaluation) run(run github.CheckRun) {
	switch {
	case run.Status != runCompleted:
		e.hold(HoldChecksPending)
	case slices.Contains(passingConclusions, run.Conclusion):
	case run.Conclusion == conclusionCancelled:
		e.hold(HoldCancelledUnsuperseded)
	case slices.Contains(failingConclusions, run.Conclusion):
		e.hold(HoldChecksFailing)
	default:
		e.unknownSource(SourceChecks)
	}
}

func (e *evaluation) status(st github.CommitStatus) {
	switch {
	case st.State == statePending:
		e.hold(HoldChecksPending)
	case slices.Contains(failingStates, st.State):
		e.hold(HoldChecksFailing)
	case st.State != "success":
		e.unknownSource(SourceStatuses)
	}
}

// requiredRuns drops optional check runs before ordering, so an optional check can never add unknown evidence.
func (e *evaluation) requiredRuns() []github.CheckRun {
	if len(e.policy.RequiredChecks) == 0 {
		return e.snap.CheckRuns
	}
	return slices.DeleteFunc(slices.Clone(e.snap.CheckRuns), func(run github.CheckRun) bool { return !e.required(run.Name) })
}

// currentRuns keeps the newest run per name, so an older cancelled run is superseded; unordered duplicates all stay current.
func (e *evaluation) currentRuns(runs []github.CheckRun) []github.CheckRun {
	if len(runs) < 2 {
		return runs
	}
	out := make([]github.CheckRun, 0, len(runs))
	for i, run := range runs {
		newest, ordered := true, true
		for j, other := range runs {
			if i == j || !strings.EqualFold(run.Name, other.Name) {
				continue
			}
			a, okA := parseTime(run.StartedAt)
			b, okB := parseTime(other.StartedAt)
			if !okA || !okB {
				ordered = false
				break
			}
			if newer(b, other.ID, a, run.ID) {
				newest = false
			}
		}
		if !ordered {
			e.unknownSource(SourceChecks)
		}
		if newest || !ordered {
			out = append(out, run)
		}
	}
	return out
}

// newer reports whether (bt, bid) is later than (at, aid), with the run ID breaking a time tie.
func newer(bt time.Time, bid int64, at time.Time, aid int64) bool {
	if bt.Equal(at) {
		return bid > aid
	}
	return bt.After(at)
}
