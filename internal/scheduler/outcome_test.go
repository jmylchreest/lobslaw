package scheduler

import (
	"context"
	"fmt"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestTaskApprovalOutcomeAdvancesWithoutRetryAndClearsOnSuccess(t *testing.T) {
	node, store := singleNodeRaft(t, "approval-outcome")
	reg := NewHandlerRegistry()
	at := time.Date(2026, 12, 31, 19, 57, 0, 0, time.UTC)
	seedTask(t, node, &pb.ScheduledTaskRecord{Id: "task", Owner: "user:alice", HandlerRef: AgentTurnHandlerRef, Schedule: "0 * * * *", Enabled: true, NextRun: timestamppb.New(at), ClaimedBy: "approval-outcome"})
	var calls int
	if err := reg.RegisterTask(AgentTurnHandlerRef, func(_ context.Context, task *pb.ScheduledTaskRecord) error {
		calls++
		// Exercise completion's merge when an operator edits the task during its run.
		edited := loadTask(t, store, task.Id)
		edited.Params = map[string]string{"checkpoint": "keep"}
		seedTask(t, node, edited)
		if calls == 1 {
			return fmt.Errorf("stopped: %w", ErrNeedsApproval)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s, err := NewScheduler(Config{NodeID: "approval-outcome"}, node, reg)
	if err != nil {
		t.Fatal(err)
	}
	s.runTaskHandler(t.Context(), loadTask(t, store, "task"), at)
	got := loadTask(t, store, "task")
	if got.Params["last_run_outcome"] != OutcomeNeedsApproval || got.Params["checkpoint"] != "keep" || got.ClaimedBy != "" || !got.NextRun.AsTime().After(at) || calls != 1 {
		t.Fatalf("approval outcome lost or occurrence retried: %v, calls=%d", got, calls)
	}
	got.ClaimedBy = "approval-outcome"
	seedTask(t, node, got)
	s.runTaskHandler(t.Context(), loadTask(t, store, "task"), got.NextRun.AsTime())
	got = loadTask(t, store, "task")
	if got.Params["last_run_outcome"] != "" || got.Params["last_error"] != "" || calls != 2 {
		t.Fatalf("successful occurrence retained a stale outcome: %v, calls=%d", got, calls)
	}
}

func TestCommitmentApprovalOutcomeKeepsAtMostOnceCompletion(t *testing.T) {
	node, _ := singleNodeRaft(t, "approval-commitment")
	seedCommitment(t, node, &pb.AgentCommitment{Id: "once", Status: "pending", ClaimedBy: "approval-commitment", HandlerRef: AgentTurnHandlerRef, DueAt: timestamppb.New(time.Now().Add(-time.Minute)), Params: map[string]string{"prompt": "check"}})
	reg := NewHandlerRegistry()
	calls := 0
	if err := reg.RegisterCommitment(AgentTurnHandlerRef, func(context.Context, *pb.AgentCommitment) error {
		calls++
		if current := loadCommitment(t, node, "once"); current.Status != "done" || current.ClaimedBy != "" {
			t.Fatalf("turn started before terminal completion: %v", current)
		}
		return fmt.Errorf("stopped: %w", ErrNeedsApproval)
	}); err != nil {
		t.Fatal(err)
	}
	s, err := NewScheduler(Config{NodeID: "approval-commitment"}, node, reg)
	if err != nil {
		t.Fatal(err)
	}
	s.runCommitmentHandler(t.Context(), loadCommitment(t, node, "once"))
	got := loadCommitment(t, node, "once")
	if got.Status != "done" || got.ClaimedBy != "" || got.Params["last_run_outcome"] != OutcomeNeedsApproval || got.Params["prompt"] != "check" || calls != 1 {
		t.Fatalf("terminal outcome lost: %v calls=%d", got, calls)
	}
	if due, err := s.nextDueTime(time.Now()); err != nil || !due.IsZero() {
		t.Fatalf("consumed occurrence became eligible to run again: due=%v err=%v", due, err)
	}
}
