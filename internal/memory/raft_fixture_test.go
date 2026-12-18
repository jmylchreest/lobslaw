package memory

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hashicorp/raft"
)

// A successful barrier proves the leader loop has finished its synchronous observers.
func waitTestRaftLeader(t *testing.T, node *RaftNode) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testRaftTimeout)
	defer cancel()
	ticker := time.NewTicker(testRaftPollInterval)
	defer ticker.Stop()
	var lastErr error
	for {
		if node.IsLeader() {
			deadline, _ := ctx.Deadline()
			if lastErr = node.Barrier(time.Until(deadline)); lastErr == nil && node.IsLeader() {
				return
			}
			if lastErr != nil && !retryableTestRaftError(lastErr) {
				t.Fatalf("leader barrier: %v", lastErr)
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("Raft leader did not become ready: %v (last barrier: %v)", ctx.Err(), lastErr)
		case <-ticker.C:
		}
	}
}

func retryableTestRaftError(err error) bool {
	return errors.Is(err, raft.ErrNotLeader) || errors.Is(err, raft.ErrLeadershipLost) || errors.Is(err, raft.ErrEnqueueTimeout)
}

// Keep fixture deadlines separate from production limits without replaying writes.
type testRaftApplier struct{ *RaftNode }

func (a testRaftApplier) Apply(raw []byte, timeout time.Duration) (any, error) {
	return a.RaftNode.Apply(raw, max(timeout, testRaftTimeout))
}

func (a testRaftApplier) ApplyOrForward(ctx context.Context, raw []byte, timeout time.Duration) (any, error) {
	return a.RaftNode.ApplyOrForward(ctx, raw, max(timeout, testRaftTimeout))
}
