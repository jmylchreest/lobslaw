package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestReminderCompletesAfterDelivery(t *testing.T) {
	t.Parallel()
	node, _ := singleNodeRaft(t, "reminder-outcome")
	handlers := NewHandlerRegistry()
	if err := handlers.RegisterCommitment(AgentTurnHandlerRef, func(ctx context.Context, c *pb.AgentCommitment) error {
		if got := loadCommitment(t, node, c.Id); got.Status != "pending" {
			t.Errorf("completed before delivery: %s", got.Status)
		}
		return ctx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	s, err := NewScheduler(Config{NodeID: "reminder-outcome"}, node, handlers)
	if err != nil {
		t.Fatal(err)
	}
	for _, failed := range []bool{false, true} {
		name, want := "done", "done"
		ctx := t.Context()
		if failed {
			name, want = "failed", "failed"
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			ctx = cancelled
		}
		seedCommitment(t, node, &pb.AgentCommitment{Id: name, HandlerRef: AgentTurnHandlerRef, Status: "pending", ClaimedBy: "reminder-outcome", DueAt: timestamppb.New(time.Now().Add(-time.Second)), Params: map[string]string{"reminder": "Stretch"}})
		c := loadCommitment(t, node, name)
		s.runCommitmentHandler(ctx, c)
		got := loadCommitment(t, node, name)
		if got.Status != "done" || got.Params["reminder_outcome"] != want || got.ClaimedBy != "" {
			t.Fatalf("delivery outcome: %+v, want %s", got, want)
		}
		if failed && !errors.Is(ctx.Err(), context.Canceled) {
			t.Fatal("delivery did not encounter cancellation")
		}
	}
}
