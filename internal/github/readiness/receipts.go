package readiness

import (
	"iter"
	"strings"
	"time"

	"github.com/jmylchreest/lobslaw/internal/memory"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// headComplete reports a COMPLETE receipt for a whole head. PR4 replaces this with all planned slices complete.
func headComplete(r *lobslawv1.ReviewReceipt) bool {
	return r.GetStatus() == lobslawv1.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE &&
		(r.GetSliceId() == "" || r.GetSliceId() == WholeHeadSlice) && r.GetCreatedAt().CheckValid() == nil
}

// samePullRequest compares every identity field except the head and base, which decide exact or earlier.
func samePullRequest(k, o memory.ReviewKey) bool {
	o.HeadSHA, o.BaseSHA = k.HeadSHA, k.BaseSHA
	return k == o
}

// receipts sets the reviewed-head hold and the new-head and re-request releases, and returns whether a re-request cleared them.
func (e *evaluation) receipts(receipts []*lobslawv1.ReviewReceipt) (rerequested bool) {
	key := e.snap.Key
	exact, earlier := false, false
	for _, r := range receipts {
		rk := memory.ReviewKeyOf(r)
		if !headComplete(r) || !samePullRequest(key, rk) {
			continue
		}
		if at := r.GetCreatedAt().AsTime(); !e.hasBaseline || at.After(e.baseline) {
			e.baseline, e.hasBaseline = at, true
		}
		if rk == key {
			exact = true
		} else if rk.HeadSHA != key.HeadSHA {
			earlier = true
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
