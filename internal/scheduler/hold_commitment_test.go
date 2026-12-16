package scheduler

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/memory"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestSchedulerKeepsHeldCommitmentPendingUntilReleased(t *testing.T) {
	t.Parallel()
	node, store := singleNodeRaft(t, "n1")
	reg := NewHandlerRegistry()
	var fired atomic.Int32
	_ = reg.RegisterCommitment("ping", func(context.Context, *lobslawv1.AgentCommitment) error {
		fired.Add(1)
		return nil
	})
	var held atomic.Bool
	held.Store(true)
	s, err := NewScheduler(Config{NodeID: "n1", MaxSleep: 50 * time.Millisecond, HoldCommitment: func(c *lobslawv1.AgentCommitment) bool {
		return c.GetOwner() == "bot:worker" && held.Load()
	}}, node, reg)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := proto.Marshal(&lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_PUT, Id: "c1", Payload: &lobslawv1.LogEntry_Commitment{Commitment: &lobslawv1.AgentCommitment{
		Id: "c1", Owner: "bot:worker", Status: "pending", HandlerRef: "ping", DueAt: timestamppb.New(time.Now().Add(-time.Second)),
	}}})
	if _, err := node.Apply(data, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() { _ = s.Run(ctx) }()

	time.Sleep(400 * time.Millisecond)
	status := func() string {
		raw, err := store.Get(memory.BucketCommitments, "c1")
		if err != nil {
			t.Fatal(err)
		}
		var c lobslawv1.AgentCommitment
		if err := proto.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		return c.Status
	}
	if fired.Load() != 0 || status() != "pending" {
		t.Fatalf("held commitment fired %d times, status %q", fired.Load(), status())
	}

	held.Store(false)
	for deadline := time.Now().Add(3 * time.Second); fired.Load() == 0 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if fired.Load() != 1 {
		t.Fatalf("released commitment fired %d times, want 1", fired.Load())
	}
}
