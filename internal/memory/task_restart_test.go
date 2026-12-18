package memory

import (
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func createRestartFixture(t *testing.T, contract uint32, review, selfContained bool) (*TaskApprovalStore, *InboxService, *pb.CreateTaskApprovalResponse) {
	t.Helper()
	raft, fsm := newTestRaft(t)
	activateDirect(t, fsm.store, contract)
	bots := NewBotService(raft, fsm.store)
	if _, err := bots.Put(t.Context(), &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	tasks, err := NewTaskApprovalStore(raft, fsm.store)
	if err != nil {
		t.Fatal(err)
	}
	inbox := NewInboxService(raft, fsm.store, 0)
	item := &pb.BotInboxItem{Recipient: "worker", Body: "original request", Kind: pb.InboxKind_INBOX_KIND_TASK, TaskClaims: &pb.Claims{UserId: "alice"}}
	if review {
		item.Sender, item.CorrelationId = "operator", ReviewInboxPlanPrefix+"plan"
		item.SharedConversation = new(false)
	}
	created, err := tasks.CreateTaskApproval(t.Context(), &pb.CreateTaskApprovalRequest{
		Owner: "user:alice", Actor: "bot:worker", BudgetPolicy: &pb.TaskBudget{ToolCalls: 5},
		Inbox: item, SelfContainedInbox: selfContained,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tasks, inbox, created
}

func finishUncertainRestart(t *testing.T, tasks *TaskApprovalStore, inbox *InboxService, task *pb.TaskApprovalRecord, item *pb.BotInboxItem) *pb.TaskApprovalRecord {
	t.Helper()
	failed, err := tasks.FinishTaskApproval(t.Context(), &pb.FinishTaskApprovalRequest{
		Id: task.Id, Owner: task.Owner, Actor: task.Actor, Revision: task.Revision, ClaimToken: task.ClaimedBy,
		OutcomeUnknown: true, Result: "provider request failed", TurnId: "failed-turn",
		Receipts:    []*pb.TurnToolInvocation{{CallId: "failed-call", ToolName: "github_file", ExecutionStatus: "executed"}},
		BudgetSpent: &pb.TaskBudget{ToolCalls: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inbox.Resolve(t.Context(), item.Recipient, item.Id, InboxOutcome{
		ClaimRevision: item.Revision, Claimer: item.ClaimedBy, Err: status.Error(codes.Unknown, "failed turn"),
	}); err != nil {
		t.Fatal(err)
	}
	return failed.Record
}

func TestRestartUncertainLinkedTask(t *testing.T) {
	tasks, inbox, created := createRestartFixture(t, contractTaskRestart, false, true)
	failed := finishUncertainRestart(t, tasks, inbox, created.Record, created.Inbox)
	item, err := inbox.Get(t.Context(), created.Inbox.Recipient, created.Inbox.Id)
	if err != nil || item.Status != pb.InboxStatus_INBOX_STATUS_FAILED || item.CompletedAt == nil {
		t.Fatalf("original failed inbox item = %v, %v", item, err)
	}
	q := &pb.RestartTaskApprovalRequest{Id: failed.Id, Owner: failed.Owner, Revision: failed.Revision, AcknowledgeDuplicateRisk: true}
	if _, err := inbox.Retry(t.Context(), item.Recipient, item.Id); err == nil {
		t.Fatal("inbox retry bypassed task approval")
	}
	if _, err := tasks.RecoverTaskApproval(t.Context(), &pb.RecoverTaskApprovalRequest{
		Id: q.Id, Owner: q.Owner, Revision: q.Revision, AcknowledgeDuplicateRisk: true,
	}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("checkpoint recovery = %v", err)
	}
	for _, c := range []struct {
		name string
		edit func(*pb.RestartTaskApprovalRequest)
		code codes.Code
	}{
		{"owner only", func(q *pb.RestartTaskApprovalRequest) { q.Owner = "user:bob" }, codes.NotFound},
		{"acknowledgement", func(q *pb.RestartTaskApprovalRequest) { q.AcknowledgeDuplicateRisk = false }, codes.InvalidArgument},
		{"revision", func(q *pb.RestartTaskApprovalRequest) { q.Revision-- }, codes.Aborted},
	} {
		t.Run(c.name, func(t *testing.T) {
			bad := proto.CloneOf(q)
			c.edit(bad)
			if _, err := tasks.RestartTaskApproval(t.Context(), bad); status.Code(err) != c.code {
				t.Fatalf("restart = %v, want %v", err, c.code)
			}
			current, err := inbox.Get(t.Context(), item.Recipient, item.Id)
			if err != nil || !proto.Equal(item, current) {
				t.Fatalf("refused restart changed inbox: %v, %v", current, err)
			}
		})
	}
	got, err := tasks.GetTaskApproval(t.Context(), &pb.GetTaskApprovalRequest{Id: failed.Id, Owner: failed.Owner})
	if err != nil || !got.GetRecord().GetRestartable() {
		t.Fatalf("restart capability = %v, %v", got, err)
	}
	for i := range MaxTaskRestarts {
		failed = restartAndFailAgain(t, tasks, inbox, item, q, failed, i)
	}
	q.Revision = failed.Revision
	if _, err := tasks.RestartTaskApproval(t.Context(), q); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("cap = %v", err)
	}
}

func restartAndFailAgain(t *testing.T, tasks *TaskApprovalStore, inbox *InboxService, item *pb.BotInboxItem, q *pb.RestartTaskApprovalRequest, failed *pb.TaskApprovalRecord, i int) *pb.TaskApprovalRecord {
	t.Helper()
	q.Revision = failed.Revision
	out, err := tasks.RestartTaskApproval(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	r := out.Record
	pending, err := inbox.Get(t.Context(), item.Recipient, item.Id)
	if err != nil || pending.Id != item.Id || pending.TaskId != failed.Id || pending.Status != pb.InboxStatus_INBOX_STATUS_PENDING ||
		pending.Attempts != 0 || pending.Error != "" || pending.CompletedAt != nil || pending.Result != "" {
		t.Fatalf("requeued inbox = %v, %v", pending, err)
	}
	if r.Id != failed.Id || r.SessionId != failed.SessionId || r.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_READY ||
		r.Continuation != nil || r.Operation != nil || r.BudgetSpent != nil || r.GetBudgetLimits().GetToolCalls() != 5 ||
		r.DecidedBy != "" || r.DecidedAt != nil || len(r.Grants) != 0 || len(r.Receipts) != 0 || len(r.Restarts) != i+1 ||
		!proto.Equal(r.Restarts[i].Receipts[0], failed.Receipts[0]) || r.Restarts[i].Owner != r.Owner {
		t.Fatalf("queued task = %v", r)
	}
	claimed, err := inbox.Claim(t.Context(), item.Recipient, "node")
	if err != nil || claimed == nil {
		t.Fatalf("inbox claim = %v, %v", claimed, err)
	}
	claim, err := tasks.ClaimTaskApproval(t.Context(), &pb.ClaimTaskApprovalRequest{
		Id: r.Id, Owner: r.Owner, Actor: r.Actor, Revision: r.Revision, ClaimedInbox: claimed,
	})
	if err != nil || claim.Record.ClaimedBy == "" || claim.Record.Id != failed.Id || claim.Inbox.Id != item.Id {
		t.Fatalf("execution claim = %v, %v", claim, err)
	}
	return finishUncertainRestart(t, tasks, inbox, claim.Record, claim.Inbox)
}

func TestRestartRequiresMissingOrExpiredCheckpoint(t *testing.T) {
	tasks, _, created := createRestartFixture(t, contractTaskRestart, false, true)
	r := claimApprovalTask(t, tasks, approveTask(t, tasks, pauseTask(t, tasks, created.Record)))
	now := time.Now().Add(TaskExecutionTTL + time.Second)
	tasks.now = func() time.Time { return now }
	q := &pb.RestartTaskApprovalRequest{Id: r.Id, Owner: r.Owner, Revision: r.Revision, AcknowledgeDuplicateRisk: true}
	if _, err := tasks.RestartTaskApproval(t.Context(), q); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("restarted task with a live checkpoint: %v", err)
	}
	now = r.ExpiresAt.AsTime().Add(time.Second)
	out, err := tasks.RestartTaskApproval(t.Context(), q)
	if err != nil || out.Record.GetExpiresAt().AsTime().Before(now) || out.Record.GetClaimExpiresAt() != nil {
		t.Fatalf("restart with expired checkpoint = %v, %v", out, err)
	}
	raw, err := tasks.store.loadStoredTask(r.Id)
	if err != nil || raw.Continuation != nil || len(raw.Grants) > 0 || raw.ClaimedBy != "" {
		t.Fatalf("expired authority survived restart: %v, %v", raw, err)
	}
}

func TestRestartDoesNotRefreshExpiredCallerAuthority(t *testing.T) {
	item := &pb.BotInboxItem{Status: pb.InboxStatus_INBOX_STATUS_FAILED,
		TaskClaims: &pb.Claims{UserId: "alice", ExpiresAt: timestamppb.New(time.Now().Add(-time.Hour))}}
	if _, ok := restartDeadline(item, time.Now()); ok {
		t.Fatal("expired original caller could replay")
	}
}

func TestTaskRestartContractGate(t *testing.T) {
	tasks, inbox, created := createRestartFixture(t, contractReviewHistory, true, true)
	if created.Record.SelfContainedInbox != nil {
		t.Fatal("admission marker was written before contract 15")
	}
	failed := finishUncertainRestart(t, tasks, inbox, created.Record, created.Inbox)
	q := &pb.RestartTaskApprovalRequest{Id: failed.Id, Owner: failed.Owner, Revision: failed.Revision, AcknowledgeDuplicateRisk: true}
	if _, err := tasks.RestartTaskApproval(t.Context(), q); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("restart below contract 15 = %v", err)
	}
	activateDirect(t, tasks.store, contractTaskRestart)
	if _, err := tasks.RestartTaskApproval(t.Context(), q); err != nil {
		t.Fatalf("legacy task could not restart after activation: %v", err)
	}
}

func TestRestartInboxWithExplicitlyFalseSelfContainedMarker(t *testing.T) {
	for _, tc := range []struct {
		name   string
		review bool
	}{
		{name: "trusted review dispatch", review: true},
		{name: "ordinary task", review: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			tasks, inbox, created := createRestartFixture(t, contractTaskRestart, tc.review, false)
			failed := finishUncertainRestart(t, tasks, inbox, created.Record, created.Inbox)
			stored, err := tasks.store.loadStoredTask(failed.Id)
			if err != nil {
				t.Fatal(err)
			}
			if stored.SelfContainedInbox == nil || stored.GetSelfContainedInbox() {
				t.Fatalf("stored SelfContainedInbox = %t (present %t), want explicit false", stored.GetSelfContainedInbox(), stored.SelfContainedInbox != nil)
			}
			if stored.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_OUTCOME_UNKNOWN || stored.Continuation != nil || stored.Recoverable {
				t.Fatalf("want uncertain task without a checkpoint, got %v", stored)
			}
			got, err := tasks.GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Id: failed.Id, Owner: failed.Owner})
			if err != nil {
				t.Fatal(err)
			}
			if got.GetRecord().GetRestartable() != tc.review {
				t.Errorf("Restartable = %t, want %t", got.GetRecord().GetRestartable(), tc.review)
			}
			out, err := tasks.RestartTaskApproval(ctx, &pb.RestartTaskApprovalRequest{
				Id: failed.Id, Owner: failed.Owner, Revision: failed.Revision, AcknowledgeDuplicateRisk: true,
			})
			if !tc.review {
				if status.Code(err) != codes.FailedPrecondition {
					t.Fatalf("ordinary task restart = %v, want FailedPrecondition", err)
				}
				return
			}
			if err != nil || out.GetRecord().GetId() != created.Record.Id || out.GetRecord().GetState() != pb.TaskApprovalState_TASK_APPROVAL_STATE_READY {
				t.Fatalf("requeued review task = %v, %v", out, err)
			}
			item, err := inbox.Get(ctx, created.Inbox.Recipient, created.Inbox.Id)
			if err != nil || item.GetId() != created.Inbox.Id || item.GetTaskId() != created.Record.Id || item.GetStatus() != pb.InboxStatus_INBOX_STATUS_PENDING {
				t.Fatalf("requeued review inbox = %v, %v", item, err)
			}
		})
	}
}

func TestUnclassifiedLegacyInboxCannotRestart(t *testing.T) {
	tasks, inbox, created := createRestartFixture(t, contractReviewHistory, false, true)
	failed := finishUncertainRestart(t, tasks, inbox, created.Record, created.Inbox)
	activateDirect(t, tasks.store, contractTaskRestart)
	ctx := t.Context()
	got, err := tasks.GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Id: failed.Id, Owner: failed.Owner})
	if err != nil || got.GetRecord().GetRestartable() {
		t.Fatalf("legacy task restart capability = %v, %v", got, err)
	}
	q := &pb.RestartTaskApprovalRequest{Id: failed.Id, Owner: failed.Owner, Revision: failed.Revision, AcknowledgeDuplicateRisk: true}
	if _, err := tasks.RestartTaskApproval(ctx, q); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("legacy task restart = %v", err)
	}

	item, err := inbox.Get(ctx, created.Inbox.Recipient, created.Inbox.Id)
	if err != nil {
		t.Fatal(err)
	}
	item.Status = pb.InboxStatus_INBOX_STATUS_PENDING
	failed.State = pb.TaskApprovalState_TASK_APPROVAL_STATE_READY
	failed.SelfContainedInbox = new(true)
	failed.Restarts = []*pb.TaskRestartAudit{{Owner: failed.Owner, RestartedAt: timestamppb.Now()}}
	if err := tasks.writeTaskRestart(ctx, failed, item); status.Code(err) != codes.Aborted {
		t.Fatalf("FSM accepted restart without persisted input eligibility: %v", err)
	}
}

func TestRestartReviewReceiptKeepsOriginalAttempt(t *testing.T) {
	_, store := newReviewStack(t, contractTaskRestart)
	key := testReviewKey()
	initial := testReceipt(key, "slice-1", pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_UNCERTAIN)
	restarted := testReceipt(key, initial.SliceId, pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE)
	restarted.TaskRestartCount = 1
	for _, receipt := range []*pb.ReviewReceipt{initial, restarted, restarted} {
		if _, err := store.PutReceipt(t.Context(), receipt); err != nil {
			t.Fatal(err)
		}
	}
	byRestart := make(map[uint32]*pb.ReviewReceipt)
	for receipt, err := range store.Receipts(t.Context(), key) {
		if err != nil {
			t.Fatal(err)
		}
		if byRestart[receipt.TaskRestartCount] != nil {
			t.Fatalf("duplicate receipt for attempt %d", receipt.TaskRestartCount)
		}
		byRestart[receipt.TaskRestartCount] = receipt
	}
	if !proto.Equal(byRestart[0], initial) || !proto.Equal(byRestart[1], restarted) {
		t.Fatalf("review did not retain both attempts: %v", byRestart)
	}
}
