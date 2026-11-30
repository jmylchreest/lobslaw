package scheduler

import (
	"context"
	"time"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// Test helpers for the external scheduler_test package, which can import handlers that import this one.
var (
	SingleNodeRaftForTest          = singleNodeRaft
	SeedCommitmentForTest          = seedCommitment
	LoadCommitmentIfPresentForTest = loadCommitmentIfPresent
)

// FireCommitmentForTest claims and dispatches c as fireDue would, from whatever snapshot the test holds.
func (s *Scheduler) FireCommitmentForTest(ctx context.Context, c *lobslawv1.AgentCommitment, now time.Time) {
	s.tryFireCommitment(ctx, c, now)
}
