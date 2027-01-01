package scheduler

import "errors"

// ErrNeedsApproval marks an unattended occurrence that stopped for interactive approval.
var ErrNeedsApproval = errors.New("requires interactive approval")

const OutcomeNeedsApproval = "needs_approval"
