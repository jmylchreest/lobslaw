package node

import "testing"

// The completion cap is a safety margin on the summary cap — the
// output is truncated to the summary cap regardless, so this only
// stops a model that ignores its instructions generating megabytes.
// It must never be TIGHTER than what it protects, or the summariser
// cannot fill the budget it was given.
func TestTheCompletionCapNeverUndercutsTheSummaryCap(t *testing.T) {
	t.Parallel()
	for _, summary := range []int{100, 600, 2000} {
		if got := completionCapFor(summary); got <= summary {
			t.Errorf("completionCapFor(%d) = %d; the summariser could not fill its own budget",
				summary, got)
		}
	}
}

// Unset stays unset, so the summariser takes its own default rather
// than being handed a derived zero that means something else.
func TestAnUnsetSummaryCapDerivesNothing(t *testing.T) {
	t.Parallel()
	if got := completionCapFor(0); got != 0 {
		t.Errorf("completionCapFor(0) = %d, want 0 so the default applies", got)
	}
}
