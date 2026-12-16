package readiness

import "slices"

// Class is the coarse decision class a legacy reviewer's expectation is compared with: eligible, or a group of hold reasons.
type Class string

// Decision classes.
const (
	ClassEligible Class = "eligible"
	ClassDraft    Class = "draft"
	ClassNotOpen  Class = "not_open"
	ClassQuiet    Class = "quiet"
	ClassReviewed Class = "reviewed"
	ClassOwn      Class = "own_author"
	ClassFollowUp Class = "follow_up"
	ClassChecks   Class = "checks"
	ClassStacked  Class = "stacked"
	ClassEvidence Class = "evidence"
)

// classOrder is the canonical order, used for display and for choosing a primary class.
var classOrder = []Class{
	ClassEligible, ClassNotOpen, ClassDraft, ClassOwn, ClassStacked, ClassQuiet, ClassReviewed,
	ClassFollowUp, ClassChecks, ClassEvidence,
}

// Classes returns every decision class in canonical order.
func Classes() []Class { return slices.Clone(classOrder) }

// ParseClass reports whether s names a decision class.
func ParseClass(s string) (Class, bool) {
	c := Class(s)
	return c, slices.Contains(classOrder, c)
}

// ClassOfHold groups one stored hold reason; a reason outside the vocabulary is evidence trouble, never a pass.
func ClassOfHold(hold string) Class {
	switch HoldReason(hold) {
	case HoldNotOpen:
		return ClassNotOpen
	case HoldDraft, HoldDraftUnknown:
		return ClassDraft
	case HoldNotObserved, HoldQuietPeriod:
		return ClassQuiet
	case HoldReviewedHead:
		return ClassReviewed
	case HoldOwnAuthor:
		return ClassOwn
	case HoldAwaitingAuthor, HoldAmbiguousReply, HoldNegativeReply:
		return ClassFollowUp
	case HoldChecksPending, HoldChecksFailing, HoldCancelledUnsuperseded:
		return ClassChecks
	case HoldStackedBase:
		return ClassStacked
	default:
		return ClassEvidence
	}
}

// ClassesOf returns the classes of one stored decision in canonical order: eligible alone, or the group of each hold.
func ClassesOf(eligible bool, holds []string) []Class {
	if eligible && len(holds) == 0 {
		return []Class{ClassEligible}
	}
	seen := make(map[Class]struct{}, len(holds))
	for _, h := range holds {
		seen[ClassOfHold(h)] = struct{}{}
	}
	if len(seen) == 0 {
		// An ineligible decision with no recorded hold is unexplained, so it fails closed.
		return []Class{ClassEvidence}
	}
	out := make([]Class, 0, len(seen))
	for _, c := range classOrder {
		if _, ok := seen[c]; ok {
			out = append(out, c)
		}
	}
	return out
}
