// Package readiness decides, from bounded evidence, whether a pull request head is ready for an automatic review.
package readiness

// HoldReason is a reason a head must not be reviewed yet.
type HoldReason string

// ReleaseReason is a reason a follow-up hold or a reviewed-head hold no longer applies.
type ReleaseReason string

// Source names one evidence source, used for unknown and truncated evidence.
type Source string

// Hold reasons.
const (
	HoldNotOpen               HoldReason = "not_open"
	HoldDraft                 HoldReason = "draft"
	HoldDraftUnknown          HoldReason = "draft_unknown"
	HoldNotObserved           HoldReason = "not_observed"
	HoldQuietPeriod           HoldReason = "quiet_period"
	HoldReviewedHead          HoldReason = "reviewed_head"
	HoldOwnAuthor             HoldReason = "own_author"
	HoldAwaitingAuthor        HoldReason = "awaiting_author"
	HoldAmbiguousReply        HoldReason = "ambiguous_reply"
	HoldNegativeReply         HoldReason = "negative_reply"
	HoldChecksPending         HoldReason = "checks_pending"
	HoldChecksFailing         HoldReason = "checks_failing"
	HoldCancelledUnsuperseded HoldReason = "cancelled_unsuperseded"
	HoldStackedBase           HoldReason = "stacked_base"
	HoldUnknownEvidence       HoldReason = "unknown_evidence"
	HoldStaleSnapshot         HoldReason = "stale_snapshot"
	HoldTruncated             HoldReason = "truncated"
)

// Release reasons.
const (
	ReleaseReRequested     ReleaseReason = "re_requested"
	ReleaseAuthorReplied   ReleaseReason = "author_replied"
	ReleaseFollowUpTimeout ReleaseReason = "follow_up_timeout"
	ReleaseNewHead         ReleaseReason = "new_head"
)

// Evidence sources.
const (
	SourcePullRequest Source = "pull_request"
	SourceReviews     Source = "reviews"
	SourceComments    Source = "comments"
	SourceChecks      Source = "check_runs"
	SourceStatuses    Source = "statuses"
	SourceTimeline    Source = "timeline"
	SourceBase        Source = "base_pull_request"
	SourceRecheck     Source = "recheck"
	SourceAuthor      Source = "author"
	SourceHistory     Source = "review_history"
)

var (
	allHolds = []HoldReason{
		HoldNotOpen, HoldDraft, HoldDraftUnknown, HoldNotObserved, HoldQuietPeriod, HoldReviewedHead, HoldOwnAuthor, HoldAwaitingAuthor,
		HoldAmbiguousReply, HoldNegativeReply, HoldChecksPending, HoldChecksFailing, HoldCancelledUnsuperseded,
		HoldStackedBase, HoldUnknownEvidence, HoldStaleSnapshot, HoldTruncated,
	}
	allReleases = []ReleaseReason{ReleaseReRequested, ReleaseAuthorReplied, ReleaseFollowUpTimeout, ReleaseNewHead}
)

// Holds returns every hold reason in canonical order.
func Holds() []HoldReason { return append([]HoldReason(nil), allHolds...) }

// Releases returns every release reason in canonical order.
func Releases() []ReleaseReason { return append([]ReleaseReason(nil), allReleases...) }

// Strings converts typed reasons to the bounded strings stored in a decision record.
func Strings[T ~string](reasons []T) []string {
	out := make([]string, len(reasons))
	for i, r := range reasons {
		out[i] = string(r)
	}
	return out
}
