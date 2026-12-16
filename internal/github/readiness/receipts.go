package readiness

import (
	"iter"
	"slices"
	"strings"
	"time"

	"github.com/jmylchreest/lobslaw/internal/memory"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// Head-complete marker vocabulary.
const (
	// HeadCompleteSlice is the reserved slice ID of the head-level marker written once every planned slice is COMPLETE.
	HeadCompleteSlice = "head-complete"
	// HeadCompletePerspective is the perspective recorded on a head-complete marker.
	HeadCompletePerspective = "head"
)

// BaseReviewed is the value for BaseState.ReviewedHead: the base pull request's head must be the child's pinned base commit, in the same repository, owner, bot and profile, and fully reviewed.
func BaseReviewed(child, base memory.ReviewKey, basePlanned []string, baseReceipts []*lobslawv1.ReviewReceipt) bool {
	if base.HeadSHA != child.BaseSHA || base.PRNumber == child.PRNumber || base.Owner != child.Owner || base.BotID != child.BotID ||
		base.Repository != child.Repository || base.ProfileSkill != child.ProfileSkill || base.ProfileVersion != child.ProfileVersion {
		return false
	}
	_, ok := HeadReviewed(base, basePlanned, baseReceipts)
	return ok
}

// sliceComplete reports a valid COMPLETE slice receipt whose recheck matches its own head and base.
func sliceComplete(r *lobslawv1.ReviewReceipt) bool {
	return r.GetStatus() == lobslawv1.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE && r.GetCreatedAt().CheckValid() == nil &&
		len(r.GetMissingPaths()) == 0 && r.GetRecheckHeadSha() == r.GetHeadSha() && r.GetRecheckBaseSha() == r.GetBaseSha()
}

// HeadReviewed is true only when every planned slice has a COMPLETE receipt bound to exactly key; at is the newest of them.
func HeadReviewed(key memory.ReviewKey, planned []string, receipts []*lobslawv1.ReviewReceipt) (at time.Time, ok bool) {
	if len(planned) == 0 {
		return time.Time{}, false
	}
	for _, id := range planned {
		found := false
		for _, r := range receipts {
			if r.GetSliceId() != id || !sliceComplete(r) || memory.ReviewKeyOf(r) != key {
				continue
			}
			found = true
			if t := r.GetCreatedAt().AsTime(); t.After(at) {
				at = t
			}
		}
		if !found {
			return time.Time{}, false
		}
	}
	return at, true
}

// headMarker reports a well-formed head-complete marker: COMPLETE, own recheck, and a sorted unique non-empty list of planned slice IDs.
func headMarker(r *lobslawv1.ReviewReceipt) bool {
	covered := r.GetCoveredPaths()
	return r.GetSliceId() == HeadCompleteSlice && sliceComplete(r) && len(covered) > 0 && slices.IsSorted(covered) && len(slices.Compact(slices.Clone(covered))) == len(covered) && !slices.Contains(covered, HeadCompleteSlice)
}

// samePullRequest compares every identity field except the head and base, which decide exact or earlier.
func samePullRequest(k, o memory.ReviewKey) bool {
	o.HeadSHA, o.BaseSHA = k.HeadSHA, k.BaseSHA
	return k == o
}

// usableEarlier is whether a completed head can serve as key's earlier-head baseline: same pull request and profile, another head, a real time.
func usableEarlier(key, earlier memory.ReviewKey, completedAt time.Time) bool {
	return samePullRequest(key, earlier) && earlier.HeadSHA != key.HeadSHA && !completedAt.IsZero()
}

// receipts sets the reviewed-head hold and the new-head and re-request releases, and returns whether a re-request cleared them.
func (e *evaluation) receipts(receipts []*lobslawv1.ReviewReceipt, planned []string) (rerequested bool) {
	key := e.snap.Key
	exactAt, exact := HeadReviewed(key, planned, receipts)
	earlier := false
	if exact {
		e.baseline, e.hasBaseline = exactAt, true
	}
	for _, r := range receipts {
		rk := memory.ReviewKeyOf(r)
		if !headMarker(r) || !samePullRequest(key, rk) || rk.HeadSHA == key.HeadSHA {
			continue
		}
		earlier = true
		if at := r.GetCreatedAt().AsTime(); !e.hasBaseline || at.After(e.baseline) {
			e.baseline, e.hasBaseline = at, true
		}
	}
	for _, h := range e.snap.Earlier {
		if !usableEarlier(key, h.Key, h.CompletedAt) {
			continue
		}
		earlier = true
		if !e.hasBaseline || h.CompletedAt.After(e.baseline) {
			e.baseline, e.hasBaseline = h.CompletedAt, true
		}
	}
	if !e.hasBaseline {
		return false
	}
	rerequested = e.reRequestedAfter(e.baseline)
	switch {
	case rerequested:
		e.release(ReleaseReRequested)
	case exact:
		e.hold(HoldReviewedHead)
	}
	if earlier && !exact {
		e.release(ReleaseNewHead)
	}
	return rerequested
}

// reRequestedAfter is true when the newest reviewer request or removal after at is a request made by the author.
func (e *evaluation) reRequestedAfter(at time.Time) bool {
	var newest time.Time
	requested := false
	for _, ev := range e.snap.Timeline {
		if (ev.Event != "review_requested" && ev.Event != "review_request_removed") || !strings.EqualFold(ev.RequestedReviewer, e.policy.ReviewerLogin) {
			continue
		}
		when, ok := parseTime(ev.CreatedAt)
		if !ok {
			e.unknownSource(SourceTimeline)
			return false
		}
		if when.After(at) && !when.Before(newest) {
			newest = when
			requested = ev.Event == "review_requested" && e.snap.Author != "" && strings.EqualFold(ev.ReviewRequester, e.snap.Author)
		}
	}
	return requested
}

func parseTime(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, s)
	return t, err == nil
}

// ReceiptsOf collects a receipt listing, stopping at the first error.
func ReceiptsOf(seq iter.Seq2[*lobslawv1.ReviewReceipt, error]) ([]*lobslawv1.ReviewReceipt, error) {
	var out []*lobslawv1.ReviewReceipt
	for r, err := range seq {
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}
