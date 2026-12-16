package readiness

import lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"

// stack holds a stacked pull request until its base is merged or, if the policy allows, has a complete head receipt.
func (e *evaluation) stack() {
	if e.snap.BaseRef == "" || e.snap.DefaultBranch == "" {
		e.unknownSource(SourcePullRequest)
		return
	}
	if !e.snap.stacked() {
		return
	}
	if _, bad := e.snap.gap(SourceBase); bad {
		return
	}
	base := e.snap.Base
	reviewedOK := e.policy.StackPolicy == lobslawv1.ReviewStackPolicy_REVIEW_STACK_POLICY_BASE_MERGED_OR_REVIEWED
	if base.Found && (base.Merged || reviewedOK && base.ReviewedHead) {
		return
	}
	e.hold(HoldStackedBase)
}
