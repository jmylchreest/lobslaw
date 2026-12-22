package memory

import (
	"context"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/protobuf/proto"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// The control fence is the index of the barrier that completed, not
// whatever AppliedIndex() reads afterwards. Raft publishes AppliedIndex
// separately from completing the barrier, so the two can differ in
// either direction. Here more entries apply after the barrier completes,
// which moves AppliedIndex past it deterministically.
func TestReadControlUsesCompletedBarrierIndex(t *testing.T) {
	t.Parallel()
	node, _ := newTestRaft(t)
	data, err := proto.Marshal(&lobslawv1.LogEntry{
		Op: lobslawv1.LogOp_LOG_OP_PUT,
		Id: "rule-after-barrier",
		Payload: &lobslawv1.LogEntry_PolicyRule{PolicyRule: &lobslawv1.PolicyRule{
			Id: "rule-after-barrier", Subject: "user:alice", Action: "memory:read",
			Resource: "*", Effect: "allow", Priority: 10,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var barrierIndex uint64
	node.controlBarrier = func(timeout time.Duration) raft.Future {
		future := node.Raft.Barrier(timeout)
		if err := future.Error(); err != nil {
			t.Errorf("barrier: %v", err)
			return future
		}
		barrierIndex = future.(raft.IndexFuture).Index()
		for range 3 {
			if err := node.Raft.Apply(data, timeout).Error(); err != nil {
				t.Errorf("apply after barrier: %v", err)
				return future
			}
		}
		return future
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	lease, view, err := node.readControl(ctx)
	if err != nil {
		t.Fatalf("readControl: %v", err)
	}
	lease.release()
	if applied := node.Raft.AppliedIndex(); applied <= barrierIndex {
		t.Fatalf("AppliedIndex %d did not move past the barrier %d", applied, barrierIndex)
	}
	if view.index != barrierIndex {
		t.Fatalf("control index = %d, want the completed barrier's index %d", view.index, barrierIndex)
	}
}
