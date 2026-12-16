package node

import (
	"errors"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/internal/memory"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestDeletingABotCancelsItsQueuedWorkAndSchedules(t *testing.T) {
	n := scheduledContextNode(t, compute.NewMockProviderFunc(func(compute.ChatRequest, int) (compute.MockResponse, error) {
		return compute.MockResponse{Content: "Done."}, nil
	}))
	ctx := t.Context()
	alice := &types.Claims{UserID: "alice"}
	svc := console.New(console.Config{
		Bots: n.botSvc, Groups: memory.NewGroupService(n.raft, n.store), Inbox: n.inboxSvc,
		Routines: &routineAdapter{store: n.store, apply: n.raft.ApplyOrForward},
	})
	for _, id := range []string{"worker", "other"} {
		if _, err := n.botSvc.Put(ctx, &pb.BotRecord{Id: id, Owner: "user:alice", Enabled: true}, 0); err != nil {
			t.Fatal(err)
		}
	}
	post := func(bot, body string) *pb.BotInboxItem {
		t.Helper()
		item, err := n.inboxSvc.Post(ctx, &pb.BotInboxItem{Recipient: bot, Sender: "operator", RequestedBy: "user:alice", Kind: pb.InboxKind_INBOX_KIND_TASK, Body: body})
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	one, two, kept := post("worker", "one"), post("worker", "two"), post("other", "kept")
	claimed := post("worker", "running")
	if _, err := n.inboxSvc.Claim(ctx, "worker", "node-x"); err != nil {
		t.Fatal(err)
	}
	// The claim took the highest-priority oldest item, so reload to see which was claimed.
	live := ""
	for _, item := range []*pb.BotInboxItem{one, two, claimed} {
		got, err := n.inboxSvc.Get(ctx, "worker", item.Id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status == pb.InboxStatus_INBOX_STATUS_CLAIMED {
			live = got.Id
		}
	}
	putTestSchedule(t, n, &pb.ScheduledTaskRecord{Id: "routine", Owner: "bot:worker", Enabled: true, Schedule: "* * * * *", NextRun: timestamppb.Now(), Params: map[string]string{"requested_by": "user:alice"}})
	putTestSchedule(t, n, &pb.ScheduledTaskRecord{Id: "other-routine", Owner: "bot:other", Enabled: true, Schedule: "* * * * *", NextRun: timestamppb.Now()})
	commitment, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "once", Payload: &pb.LogEntry_Commitment{Commitment: &pb.AgentCommitment{Id: "once", Owner: "bot:worker", Status: "pending", DueAt: timestamppb.New(time.Now().Add(time.Hour))}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.raft.Apply(commitment, time.Second); err != nil {
		t.Fatal(err)
	}

	impact, err := svc.BotDeleteImpact(ctx, alice, "worker")
	if err != nil {
		t.Fatal(err)
	}
	if impact.QueuedJobs != 2 || impact.HeldJobs != 1 || impact.Schedules != 2 {
		t.Fatalf("impact = %+v, want 2 queued, 1 held, 2 schedules", impact)
	}
	if _, err := svc.BotDeleteImpact(ctx, &types.Claims{UserID: "bob"}, "worker"); !errors.Is(err, console.ErrForbidden) {
		t.Fatalf("non-owner counts: %v", err)
	}
	if err := svc.DeleteBot(ctx, &types.Claims{UserID: "bob"}, "worker"); !errors.Is(err, console.ErrForbidden) {
		t.Fatalf("non-owner delete: %v", err)
	}

	if err := svc.DeleteBot(ctx, alice, "worker"); err != nil {
		t.Fatal(err)
	}
	for _, item := range []*pb.BotInboxItem{one, two, claimed} {
		got, err := n.inboxSvc.Get(ctx, "worker", item.Id)
		if err != nil {
			t.Fatalf("a cancelled job must stay recorded: %v", err)
		}
		want := pb.InboxStatus_INBOX_STATUS_CANCELLED
		if item.Id == live {
			want = pb.InboxStatus_INBOX_STATUS_CLAIMED
		}
		if got.Status != want {
			t.Fatalf("item %s is %v, want %v", item.Id, got.Status, want)
		}
	}
	if got, _ := n.inboxSvc.Get(ctx, "other", kept.Id); got.Status != pb.InboxStatus_INBOX_STATUS_PENDING {
		t.Fatalf("another bot's job was touched: %v", got.Status)
	}
	if scheduleRecord(t, n, "routine").Enabled || !scheduleRecord(t, n, "other-routine").Enabled {
		t.Fatal("delete must disable only the deleted bot's routine")
	}
	raw, err := n.store.Get(memory.BucketCommitments, "once")
	if err != nil {
		t.Fatal(err)
	}
	var once pb.AgentCommitment
	if err := proto.Unmarshal(raw, &once); err != nil || once.Status != "cancelled" {
		t.Fatalf("commitment = %v, %v; want cancelled", once.Status, err)
	}
	if _, err := n.botSvc.Put(ctx, &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err == nil {
		t.Fatal("a deleted bot's id was reused")
	}
}

func TestDeletingATeamLeadIsRefusedBeforeAnythingChanges(t *testing.T) {
	n := scheduledContextNode(t, compute.NewMockProviderFunc(func(compute.ChatRequest, int) (compute.MockResponse, error) {
		return compute.MockResponse{}, nil
	}))
	ctx := t.Context()
	groups := memory.NewGroupService(n.raft, n.store)
	if _, err := n.botSvc.Put(ctx, &pb.BotRecord{Id: "chief", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := groups.Put(ctx, &pb.GroupRecord{Id: "ops", Name: "Operations", CoordinatorBotId: "chief", Owner: "user:alice"}, 0); err != nil {
		t.Fatal(err)
	}
	svc := console.New(console.Config{Bots: n.botSvc, Groups: groups, Inbox: n.inboxSvc})
	err := svc.DeleteBot(ctx, &types.Claims{UserID: "alice"}, "chief")
	if !errors.Is(err, console.ErrConflict) || err == nil || !strings.Contains(err.Error(), "Operations") {
		t.Fatalf("delete of a team lead = %v, want a conflict naming the team", err)
	}
	if _, err := n.botSvc.Get(ctx, "chief"); err != nil {
		t.Fatalf("a refused delete retired the bot: %v", err)
	}
}

func TestDeletedBotQueueIsLeftAsRecorded(t *testing.T) {
	n := scheduledContextNode(t, compute.NewMockProviderFunc(func(compute.ChatRequest, int) (compute.MockResponse, error) {
		return compute.MockResponse{Content: "Done."}, nil
	}))
	ctx := t.Context()
	if _, err := n.botSvc.Put(ctx, &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	item, err := n.inboxSvc.Post(ctx, &pb.BotInboxItem{Recipient: "worker", Sender: "operator", RequestedBy: "user:alice", Kind: pb.InboxKind_INBOX_KIND_TASK, Body: "work"})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.botSvc.Delete(ctx, "worker"); err != nil {
		t.Fatal(err)
	}
	_ = n.drainRecipient(ctx, "worker")
	got, err := n.inboxSvc.Get(ctx, "worker", item.Id)
	if err != nil || got.Status != pb.InboxStatus_INBOX_STATUS_PENDING {
		t.Fatalf("a deleted bot's item was worked or failed: %v, %v", got.GetStatus(), err)
	}
	if n.botSwitchedOff(ctx, "never-existed") {
		t.Fatal("an unknown id must keep the old behaviour")
	}
}

func TestDeletedBotTaskLinkedItemSurvivesADrainPass(t *testing.T) {
	n := scheduledContextNode(t, compute.NewMockProviderFunc(func(compute.ChatRequest, int) (compute.MockResponse, error) {
		return compute.MockResponse{Content: "Done."}, nil
	}))
	ctx := t.Context()
	if _, err := n.botSvc.Put(ctx, &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	linked, err := n.inboxSvc.LinkTask(ctx, &pb.BotInboxItem{Recipient: "worker", Sender: "operator", RequestedBy: "user:alice", Kind: pb.InboxKind_INBOX_KIND_TASK, Body: "work"}, "task-1")
	if err != nil {
		t.Fatal(err)
	}
	svc := console.New(console.Config{Bots: n.botSvc, Inbox: n.inboxSvc})
	if err := svc.DeleteBot(ctx, &types.Claims{UserID: "alice"}, "worker"); err != nil {
		t.Fatal(err)
	}
	before, err := n.inboxSvc.Get(ctx, "worker", linked.Id)
	if err != nil {
		t.Fatal(err)
	}
	if err := n.drainRecipient(ctx, "worker"); err != nil {
		t.Fatalf("drain pass: %v", err)
	}
	after, err := n.inboxSvc.Get(ctx, "worker", linked.Id)
	if err != nil || !proto.Equal(before, after) || after.Status != pb.InboxStatus_INBOX_STATUS_WAITING || after.TaskId != "task-1" {
		t.Fatalf("task-linked item changed: before %v, after %v, %v", before, after, err)
	}
}
