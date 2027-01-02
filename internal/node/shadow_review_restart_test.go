package node

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func postShadowRestart(t *testing.T, n *Node, edit func(*pb.BotInboxItem), once bool) *pb.BotInboxItem {
	t.Helper()
	ctx := t.Context()
	if _, err := n.botSvc.Put(ctx, &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	encoded := restartReviewPlan(t, "user:alice", "worker")
	draft := &pb.BotInboxItem{
		Recipient: "worker", Sender: "operator", RequestedBy: "user:alice", Kind: pb.InboxKind_INBOX_KIND_TASK,
		Body: "Review the pinned paths.\n\nPlan:\n" + encoded, CorrelationId: memory.ReviewInboxPlanPrefix + encoded,
		TaskClaims: &pb.Claims{UserId: "alice"}, SharedConversation: new(false),
		UntrustedExposure: true, ExposureClassified: true, WorkRestrictions: memory.ShadowReviewRestrictions(),
	}
	if edit != nil {
		edit(draft)
	}
	var item *pb.BotInboxItem
	var err error
	if once {
		item, err = n.inboxSvc.PostOnce(ctx, draft, "shadow-restart", time.Now())
	} else {
		item, err = n.inboxSvc.Post(ctx, draft)
	}
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func TestShadowReviewRestartsWithoutOwnerApproval(t *testing.T) {
	for _, test := range []struct {
		name string
		edit func(*pb.BotInboxItem)
		once bool
		safe bool
	}{
		{name: "native shadow ceiling", once: true, safe: true},
		{name: "narrower ceiling", once: true, safe: true, edit: func(i *pb.BotInboxItem) {
			i.WorkRestrictions.Ceilings[0].Allow = []string{"github_file"}
		}},
		{name: "wider ceiling", once: true, edit: func(i *pb.BotInboxItem) {
			i.WorkRestrictions.Ceilings[0].Allow = append(i.WorkRestrictions.Ceilings[0].Allow, "notify_telegram")
		}},
		{name: "risk tier is not a read ceiling", once: true, edit: func(i *pb.BotInboxItem) {
			i.WorkRestrictions.Ceilings[0].Allow = []string{"reversible"}
		}},
		{name: "no ceiling", once: true, edit: func(i *pb.BotInboxItem) { i.WorkRestrictions = nil }},
		{name: "ordinary bot work", once: true, edit: func(i *pb.BotInboxItem) {
			i.Sender, i.CorrelationId = "bot:other", "ordinary-work"
		}},
		{name: "spoofed correlation from another sender", once: true, edit: func(i *pb.BotInboxItem) {
			i.Sender = "bot:other"
		}},
		{name: "operator work with review prose", once: true, edit: func(i *pb.BotInboxItem) { i.CorrelationId = "ordinary-work" }},
		{name: "no native admission marker"},
	} {
		t.Run(test.name, func(t *testing.T) {
			provider := compute.NewMockProvider(
				compute.MockResponse{Err: errors.New("pod interrupted before checkpoint")},
				compute.MockResponse{Content: "Completed on retry."},
			)
			n := inboxRestartNode(t, provider, 15)
			item := postShadowRestart(t, n, test.edit, test.once)
			ctx := t.Context()
			if err := n.drainOneInboxItem(ctx, "worker"); err == nil {
				t.Fatal("interruption was ignored")
			}
			item, err := n.inboxSvc.Get(ctx, "worker", item.Id)
			if err != nil || item.GetTaskId() == "" {
				t.Fatalf("missing linked task: %v, %v", item, err)
			}
			task, err := n.taskApprovalAPI().GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Id: item.TaskId, Owner: "user:alice"})
			if err != nil {
				t.Fatal(err)
			}
			notices, err := (taskNoticeSource{n}).Notices(ctx, "user:alice")
			if err != nil {
				t.Fatal(err)
			}
			if !test.safe {
				if task.Record.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_OUTCOME_UNKNOWN || len(task.Record.Restarts) != 0 ||
					item.Status != pb.InboxStatus_INBOX_STATUS_FAILED || len(notices) != 1 {
					t.Fatalf("ordinary approval behaviour changed: %v, %v, %v", task.Record, item, notices)
				}
				if err := n.drainOneInboxItem(ctx, "worker"); err != nil || provider.CallCount() != 1 {
					t.Fatalf("unsafe work replayed: calls=%d, %v", provider.CallCount(), err)
				}
				return
			}
			if task.Record.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_READY || len(task.Record.Restarts) != 1 ||
				item.Status != pb.InboxStatus_INBOX_STATUS_PENDING || item.Error != "" || len(notices) != 0 {
				t.Fatalf("shadow review needs owner approval: %v, %v, %v", task.Record, item, notices)
			}
			if !strings.Contains(task.Record.Restarts[0].Result, "Automatic read-only shadow review restart") {
				t.Fatalf("missing automatic restart evidence: %v", task.Record.Restarts)
			}
			if notifications, _, err := n.inboxSvc.NotificationPage(ctx, "worker", "", 10); err != nil || len(notifications) != 0 {
				t.Fatalf("automatic restart left an owner notification: %v, %v", notifications, err)
			}
			if err := n.drainOneInboxItem(ctx, "worker"); err != nil {
				t.Fatal(err)
			}
			completed, err := n.inboxSvc.Get(ctx, "worker", item.Id)
			if err != nil || completed.GetTaskId() != task.Record.Id || completed.GetStatus() != pb.InboxStatus_INBOX_STATUS_DONE ||
				completed.GetResult() != "Completed on retry." || provider.CallCount() != 2 {
				t.Fatalf("fresh attempt did not complete: %v, calls=%d, %v", completed, provider.CallCount(), err)
			}
		})
	}
}

func TestShadowReviewRestartCapAsksOwner(t *testing.T) {
	provider := compute.NewMockProvider(
		compute.MockResponse{Err: errors.New("first interruption")},
		compute.MockResponse{Err: errors.New("second interruption")},
		compute.MockResponse{Err: errors.New("third interruption")},
	)
	n := inboxRestartNode(t, provider, 15)
	item := postShadowRestart(t, n, nil, true)
	ctx := t.Context()
	for attempt := 0; attempt <= memory.MaxShadowReviewRestarts; attempt++ {
		if err := n.drainOneInboxItem(ctx, "worker"); err == nil {
			t.Fatal("interruption was ignored")
		}
		current, err := n.inboxSvc.Get(ctx, "worker", item.Id)
		if err != nil {
			t.Fatal(err)
		}
		task, err := n.taskApprovalAPI().GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Id: current.TaskId, Owner: "user:alice"})
		if err != nil || len(task.GetRecord().GetRestarts()) != min(attempt+1, memory.MaxShadowReviewRestarts) {
			t.Fatalf("restart count: %v, %v", task, err)
		}
		notices, err := (taskNoticeSource{n}).Notices(ctx, "user:alice")
		if err != nil {
			t.Fatal(err)
		}
		if attempt < memory.MaxShadowReviewRestarts {
			if len(notices) != 0 || current.Status != pb.InboxStatus_INBOX_STATUS_PENDING {
				t.Fatalf("asked owner before cap: %v, %v", current, notices)
			}
		} else if len(notices) != 1 || current.Status != pb.InboxStatus_INBOX_STATUS_FAILED ||
			task.Record.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_OUTCOME_UNKNOWN || !task.Record.Restartable {
			t.Fatalf("cap did not fall back to owner approval: %v, %v, %v", current, task.Record, notices)
		}
	}
	if err := n.drainOneInboxItem(ctx, "worker"); err != nil || provider.CallCount() != 3 {
		t.Fatalf("cap replayed work: calls=%d, %v", provider.CallCount(), err)
	}
}

func TestShadowReviewResumeRequeuesBeforeRunningFreshAttempt(t *testing.T) {
	provider := compute.NewMockProvider(compute.MockResponse{Content: "Completed after deployment."})
	n := inboxRestartNode(t, provider, 14)
	item := postShadowRestart(t, n, nil, true)
	ctx := t.Context()
	claimed, err := n.inboxSvc.Claim(ctx, "worker", "lost-pod")
	if err != nil || claimed == nil {
		t.Fatalf("claim: %v, %v", claimed, err)
	}
	tasks := n.taskApprovalAPI()
	created, err := tasks.CreateTaskApproval(ctx, &pb.CreateTaskApprovalRequest{Owner: "user:alice", Actor: "bot:worker", Inbox: claimed})
	if err != nil {
		t.Fatal(err)
	}
	r := created.Record
	if _, err := tasks.FinishTaskApproval(ctx, &pb.FinishTaskApprovalRequest{
		Id: r.Id, Owner: r.Owner, Actor: r.Actor, Revision: r.Revision, ClaimToken: r.ClaimedBy, OutcomeUnknown: true,
	}); err != nil {
		t.Fatal(err)
	}
	// The interrupted worker never projected the uncertain task onto its waiting item.
	memorytest.ActivateContracts(t, n.raft, 15)
	if err := n.resumeTeamTasks(ctx, "worker"); err != nil {
		t.Fatal(err)
	}
	queued, err := n.inboxSvc.Get(ctx, "worker", item.Id)
	if err != nil || queued.GetStatus() != pb.InboxStatus_INBOX_STATUS_PENDING || provider.CallCount() != 0 {
		t.Fatalf("resume consumed a fresh attempt as a checkpoint: %v, calls=%d, %v", queued, provider.CallCount(), err)
	}
	if notices, err := (taskNoticeSource{n}).Notices(ctx, "user:alice"); err != nil || len(notices) != 0 {
		t.Fatalf("restart asked owner: %v, %v", notices, err)
	}
	if err := n.drainOneInboxItem(ctx, "worker"); err != nil {
		t.Fatal(err)
	}
	completed, err := n.inboxSvc.Get(ctx, "worker", item.Id)
	if err != nil || completed.GetStatus() != pb.InboxStatus_INBOX_STATUS_DONE || completed.GetTaskId() != r.Id || provider.CallCount() != 1 {
		t.Fatalf("fresh attempt did not run: %v, calls=%d, %v", completed, provider.CallCount(), err)
	}
}
