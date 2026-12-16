package node

import (
	"context"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func setBotEnabled(t *testing.T, n *Node, id string, enabled bool) {
	t.Helper()
	rec, err := n.botSvc.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	rec.Enabled = enabled
	if _, err := n.botSvc.Put(t.Context(), rec, rec.Revision); err != nil {
		t.Fatal(err)
	}
}

func TestDisabledBotKeepsQueuedInboxWork(t *testing.T) {
	provider := compute.NewMockProviderFunc(func(compute.ChatRequest, int) (compute.MockResponse, error) {
		return compute.MockResponse{Content: "Done."}, nil
	})
	n := scheduledContextNode(t, provider)
	memorytest.ActivateContracts(t, n.raft, 8)
	approvals, err := memory.NewTaskApprovalStore(n.raft, n.store)
	if err != nil {
		t.Fatal(err)
	}
	n.taskApprovals = &taskApprovalServer{n: n, store: approvals}
	ctx := t.Context()
	if _, err := n.botSvc.Put(ctx, &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	item, err := n.inboxSvc.Post(ctx, &pb.BotInboxItem{Recipient: "worker", Sender: "operator", RequestedBy: "user:alice", TaskClaims: turn.ClaimsToProto(&types.Claims{UserID: "alice"}), ConnectorProvenance: turn.ProvenanceClean, ExposureClassified: true, Kind: pb.InboxKind_INBOX_KIND_TASK, Body: "Do the work."})
	if err != nil {
		t.Fatal(err)
	}
	status := func() pb.InboxStatus {
		t.Helper()
		got, err := n.inboxSvc.Get(ctx, "worker", item.Id)
		if err != nil {
			t.Fatal(err)
		}
		return got.Status
	}

	setBotEnabled(t, n, "worker", false)
	_ = n.drainRecipient(ctx, "worker")
	if got := status(); got != pb.InboxStatus_INBOX_STATUS_PENDING {
		t.Fatalf("switched-off bot's item is %v, want it kept PENDING", got)
	}
	if calls := len(provider.Calls()); calls != 0 {
		t.Fatalf("switched-off bot ran %d turns", calls)
	}

	setBotEnabled(t, n, "worker", true)
	if err := n.drainRecipient(ctx, "worker"); err != nil {
		t.Fatal(err)
	}
	if got := status(); got != pb.InboxStatus_INBOX_STATUS_DONE {
		t.Fatalf("after switching on, item is %v, want DONE", got)
	}
}

func TestDisabledBotScheduleSkipsWithoutQueueing(t *testing.T) {
	n := scheduledContextNode(t, compute.NewMockProviderFunc(func(compute.ChatRequest, int) (compute.MockResponse, error) {
		return compute.MockResponse{Content: "Done."}, nil
	}))
	ctx := t.Context()
	if _, err := n.botSvc.Put(ctx, &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	task := &pb.ScheduledTaskRecord{Id: "routine", Name: "Check", Owner: "bot:worker", NextRun: timestamppb.New(time.Now().Add(-time.Minute)), Params: map[string]string{"prompt": "Check.", "requested_by": "user:alice", "roles": "[]"}}
	queued := func() int {
		t.Helper()
		items, err := n.inboxSvc.List(ctx, "worker", memory.InboxFilter{})
		if err != nil {
			t.Fatal(err)
		}
		return len(items)
	}

	setBotEnabled(t, n, "worker", false)
	if err := n.runTaskAsAgentTurn(ctx, task); err != nil {
		t.Fatalf("a skipped run must not report an error: %v", err)
	}
	if queued() != 0 || task.Params["last_dispatch_status"] == "queued" {
		t.Fatalf("switched-off bot's schedule queued work: %d items, status %q", queued(), task.Params["last_dispatch_status"])
	}

	setBotEnabled(t, n, "worker", true)
	if err := n.runTaskAsAgentTurn(ctx, task); err != nil {
		t.Fatal(err)
	}
	if queued() != 1 {
		t.Fatalf("after switching on, the schedule queued %d items, want 1", queued())
	}
}

func TestSwitchedOffBotHoldsItsCommitmentsAndReviewSchedules(t *testing.T) {
	n := scheduledContextNode(t, compute.NewMockProviderFunc(func(compute.ChatRequest, int) (compute.MockResponse, error) {
		return compute.MockResponse{}, nil
	}))
	ctx := t.Context()
	if _, err := n.botSvc.Put(ctx, &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	mine, user := &pb.AgentCommitment{Id: "c1", Owner: "bot:worker"}, &pb.AgentCommitment{Id: "c2", Owner: "user:alice"}
	review := &pb.ScheduledTaskRecord{Id: "review", Owner: "bot:worker", Params: map[string]string{}}
	if n.holdBotCommitment(mine) || n.holdBotCommitment(user) {
		t.Fatal("an enabled Hob's commitment was held")
	}
	if err := n.runReviewTask(ctx, review); err == nil {
		t.Fatal("test premise: an enabled Hob's review run should reach the unavailable service")
	}

	setBotEnabled(t, n, "worker", false)
	if !n.holdBotCommitment(mine) || n.holdBotCommitment(user) {
		t.Fatal("a switched-off Hob's commitment must be held, and only that Hob's")
	}
	for name, run := range map[string]func(context.Context, *pb.ScheduledTaskRecord) error{"review": n.runReviewTask, "discovery": n.runReviewDiscoveryTask} {
		if err := run(ctx, review); err != nil {
			t.Fatalf("%s run for a switched-off Hob must skip quietly: %v", name, err)
		}
	}

	setBotEnabled(t, n, "worker", true)
	if n.holdBotCommitment(mine) {
		t.Fatal("switching on must release the commitment")
	}
	if err := n.botSvc.Delete(ctx, "worker"); err != nil {
		t.Fatal(err)
	}
	if n.holdBotCommitment(mine) {
		t.Fatal("a deleted Hob's commitment follows the delete path, not the hold")
	}
}
