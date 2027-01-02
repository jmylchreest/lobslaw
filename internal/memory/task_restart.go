package memory

import (
	"context"
	"errors"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/ids"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

const MaxTaskRestarts = 3

// MaxShadowReviewRestarts leaves the final restart for an explicit owner decision.
const MaxShadowReviewRestarts = 2

// Restart before exposing uncertain metadata to approval views or notification readers.
func (s *TaskApprovalStore) autoRestartShadowReview(ctx context.Context, task *pb.TaskApprovalRecord) (*pb.TaskApprovalRecord, error) {
	if !restartCandidate(task) || len(task.Restarts) >= MaxShadowReviewRestarts ||
		!s.store.taskRestartActive() || !shadowReviewReadOnly(task.WorkRestrictions) {
		return task, nil
	}
	item, err := s.restartInbox(task)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "read shadow review inbox: %v", err)
	}
	if !isReviewInbox(item) || !restartInputAvailable(task, item) || !shadowReviewReadOnly(item.WorkRestrictions) || item.TaskId != task.Id ||
		item.RequestedBy != task.Owner || task.Actor != "bot:"+item.Recipient ||
		task.Owner != "user:"+item.TaskClaims.GetUserId() {
		return task, nil
	}
	admitted, err := NewInboxService(nil, s.store, 0).ReviewInboxAdmitted(item.Recipient, item.Id)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "read shadow review admission: %v", err)
	}
	deadline, ok := restartDeadline(item, s.now())
	if !admitted || !ok {
		return task, nil
	}
	restarted, err := s.restartTask(ctx, task, item, deadline, true)
	if status.Code(err) == codes.Aborted {
		// Another reader restarted it first: show what is stored now.
		return s.load(task.Id, task.Owner)
	}
	return restarted, err
}

func usesTaskRestart(entry *pb.LogEntry) bool {
	task := entry.GetTaskApproval()
	if task == nil {
		task = entry.GetTaskAdmission().GetTask()
	}
	return entry.GetTaskRestart() != nil || entry.GetReviewReceipt().GetTaskRestartCount() > 0 ||
		(task != nil && (task.SelfContainedInbox != nil || task.InitialBudgetPolicy != nil || len(task.Restarts) > 0))
}

func restartCandidate(task *pb.TaskApprovalRecord) bool {
	return task.State == pb.TaskApprovalState_TASK_APPROVAL_STATE_OUTCOME_UNKNOWN &&
		!task.Recoverable && len(task.Restarts) < MaxTaskRestarts && task.SessionId != "" &&
		strings.HasPrefix(task.Actor, "bot:")
}

func restartInputAvailable(task *pb.TaskApprovalRecord, item *pb.BotInboxItem) bool {
	if task.CoordinatorConversation || item.GetKind() != pb.InboxKind_INBOX_KIND_TASK {
		return false
	}
	// A review dispatch slice carries its whole plan in the reserved
	// namespace, whoever admitted it and whether or not it was marked.
	if isReviewInbox(item) {
		return true
	}
	return task.GetSelfContainedInbox()
}

// Older tasks have no inverse inbox pointer. Look up the durable binding under
// the actor's inbox, including terminal items that still exist.
func (s *TaskApprovalStore) restartInbox(task *pb.TaskApprovalRecord) (*pb.BotInboxItem, error) {
	recipient := strings.TrimPrefix(task.Actor, "bot:")
	var item *pb.BotInboxItem
	err := s.store.ForEachPrefix(BucketBotInbox, recipient+":", func(_ string, raw []byte) error {
		candidate := new(pb.BotInboxItem)
		if err := proto.Unmarshal(raw, candidate); err != nil {
			return err
		}
		if candidate.TaskId != task.Id {
			return nil
		}
		if item != nil {
			return errors.New("task has multiple inbox bindings")
		}
		item = candidate
		return nil
	})
	return item, err
}

func restartDeadline(item *pb.BotInboxItem, now time.Time) (time.Time, bool) {
	if item == nil || item.TaskClaims.GetUserId() == "" ||
		(item.Status != pb.InboxStatus_INBOX_STATUS_FAILED && item.Status != pb.InboxStatus_INBOX_STATUS_WAITING) {
		return time.Time{}, false
	}
	deadline := now.Add(TaskApprovalTTL)
	if expires := item.TaskClaims.GetExpiresAt(); expires != nil {
		deadline = minTime(deadline, expires.AsTime())
	}
	return deadline, now.Before(deadline)
}

func (s *TaskApprovalStore) ownerTaskMetadata(r *pb.TaskApprovalRecord) *pb.TaskApprovalRecord {
	out := taskMetadata(r)
	s.markRestartable(out)
	return out
}

func (s *TaskApprovalStore) markRestartable(r *pb.TaskApprovalRecord) {
	if restartCandidate(r) && s.store.taskRestartActive() {
		if item, err := s.restartInbox(r); err == nil && restartInputAvailable(r, item) {
			_, r.Restartable = restartDeadline(item, s.now())
		}
	}
}

func (s *Store) taskRestartActive() bool {
	contract, err := s.ContractState()
	return err == nil && contract.Active >= contractTaskRestart
}

func (s *TaskApprovalStore) RestartTaskApproval(ctx context.Context, q *pb.RestartTaskApprovalRequest) (*pb.RestartTaskApprovalResponse, error) {
	if q == nil || !q.AcknowledgeDuplicateRisk {
		return nil, status.Error(codes.InvalidArgument, "explicit acknowledgement of possible duplicate effects required")
	}
	task, err := s.load(q.Id, q.Owner)
	if err != nil {
		return nil, err
	}
	if err = checkTaskRevision(task, q.Revision); err != nil {
		return nil, err
	}
	if !s.store.taskRestartActive() {
		return nil, status.Error(codes.FailedPrecondition, "task restart requires active data contract 15")
	}
	if task.Recoverable {
		return nil, status.Error(codes.FailedPrecondition, "task has a recoverable checkpoint; use recovery")
	}
	if len(task.Restarts) >= MaxTaskRestarts {
		return nil, status.Error(codes.FailedPrecondition, "task restart limit reached")
	}
	if !restartCandidate(task) {
		return nil, status.Error(codes.FailedPrecondition, "only uncertain linked tasks can restart")
	}
	item, err := s.restartInbox(task)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "read linked inbox: %v", err)
	}
	now := s.now()
	deadline, ok := restartDeadline(item, now)
	if !ok {
		return nil, status.Error(codes.FailedPrecondition, "linked inbox work or its original caller authority is unavailable")
	}
	if !restartInputAvailable(task, item) {
		return nil, status.Error(codes.FailedPrecondition, "original task input cannot be rebuilt from the linked inbox assignment")
	}
	task, err = s.restartTask(ctx, task, item, deadline, false)
	if err != nil {
		return nil, err
	}
	return &pb.RestartTaskApprovalResponse{Record: taskMetadata(task)}, nil
}

func (s *TaskApprovalStore) restartTask(ctx context.Context, task *pb.TaskApprovalRecord, item *pb.BotInboxItem, deadline time.Time, automatic bool) (*pb.TaskApprovalRecord, error) {
	task = cloneTask(task)
	result := task.Result
	if automatic {
		result = "Automatic read-only shadow review restart: " + result
	}
	task.Restarts = append(task.Restarts, &pb.TaskRestartAudit{
		Owner: task.Owner, RestartedAt: timestamppb.New(s.now()), TurnId: task.TurnId,
		Result: result, Receipts: task.Receipts, BudgetSpent: task.BudgetSpent,
	})
	clearTaskAuthority(task)
	task.State = pb.TaskApprovalState_TASK_APPROVAL_STATE_READY
	task.ExpiresAt = timestamppb.New(deadline)
	task.Operation, task.DecidedBy, task.DecidedAt = nil, "", nil
	task.Transcript, task.Receipts, task.TranscriptStart = nil, nil, 0
	task.TurnId, task.Result = "", ""
	if task.InitialBudgetPolicy == nil {
		task.InitialBudgetPolicy = task.BudgetPolicy
	}
	task.BudgetPolicy, task.BudgetLimits, task.BudgetSpent = task.InitialBudgetPolicy, task.InitialBudgetPolicy, nil

	item.Status = pb.InboxStatus_INBOX_STATUS_PENDING
	item.Attempts, item.Error, item.Result = 0, "", ""
	item.CompletedAt, item.ClaimedBy, item.ClaimExpiresAt = nil, "", nil
	item.ToolsUsed, item.TokensUsed, item.CostUsd = nil, 0, 0
	if err := s.writeTaskRestart(ctx, task, item); err != nil {
		return nil, err
	}
	return task, nil
}

func (s *TaskApprovalStore) claimTaskRestart(ctx context.Context, task *pb.TaskApprovalRecord, q *pb.ClaimTaskApprovalRequest) (*pb.ClaimTaskApprovalResponse, error) {
	claimed := q.ClaimedInbox
	if claimed == nil || claimed.TaskId != task.Id || task.Actor != "bot:"+claimed.Recipient || !validTaskBudget(q.BudgetPolicy) {
		return nil, status.Error(codes.InvalidArgument, "linked inbox claim and valid budget required to restart task")
	}
	item, err := NewInboxService(nil, s.store, 0).Get(ctx, claimed.Recipient, claimed.Id)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "read linked inbox: %v", err)
	}
	now := s.now()
	if item.TaskId != task.Id || item.Status != pb.InboxStatus_INBOX_STATUS_CLAIMED ||
		item.Revision != claimed.Revision || item.ClaimedBy != claimed.ClaimedBy || item.ClaimedBy == "" || claimExpired(item, now) {
		return nil, status.Error(codes.Aborted, "linked inbox claim changed")
	}
	if task.BudgetPolicy == nil {
		// Pre-contract-15 initial legs only recorded a policy if they checkpointed.
		task.InitialBudgetPolicy, task.BudgetPolicy, task.BudgetLimits = q.BudgetPolicy, q.BudgetPolicy, q.BudgetPolicy
	}
	task.State = pb.TaskApprovalState_TASK_APPROVAL_STATE_RUNNING
	task.ClaimedBy = ids.New()
	task.ClaimExpiresAt = timestamppb.New(minTime(task.ExpiresAt.AsTime(), now.Add(s.executionTTL(task.Actor))))
	item.Status, item.ClaimExpiresAt = pb.InboxStatus_INBOX_STATUS_WAITING, nil
	if err := s.writeTaskRestart(ctx, task, item); err != nil {
		return nil, err
	}
	return &pb.ClaimTaskApprovalResponse{Record: task, Inbox: item}, nil
}

func (s *TaskApprovalStore) writeTaskRestart(ctx context.Context, task *pb.TaskApprovalRecord, item *pb.BotInboxItem) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	task.Revision++
	item.Revision++
	data, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_TaskRestart{
		TaskRestart: &pb.TaskRestart{Task: task, Inbox: item},
	}})
	if err != nil {
		return err
	}
	result, err := s.raft.ApplyOrForward(ctx, data, taskAdmissionTimeout)
	if err == nil {
		err, _ = result.(error)
	}
	switch {
	case errors.Is(err, ErrClaimConflict):
		return status.Error(codes.Aborted, "task or inbox changed; refresh before retrying")
	case errors.Is(err, ErrInboxFull):
		return status.Error(codes.ResourceExhausted, err.Error())
	case err != nil:
		return status.Errorf(codes.Unavailable, "persist task restart: %v", err)
	default:
		return nil
	}
}

func (f *FSM) applyTaskRestart(restart *pb.TaskRestart) error {
	task, item := restart.GetTask(), restart.GetInbox()
	if task == nil || item == nil || task.Revision < 2 || item.Revision < 2 || task.Actor != "bot:"+item.Recipient || task.Id != item.TaskId {
		return errors.New("invalid linked task restart")
	}
	previous, err := f.store.loadStoredTask(task.Id)
	if err != nil {
		return orStorage(err, ErrClaimConflict)
	}
	key := inboxKey(item.Recipient, item.Id)
	oldItem, err := NewInboxService(nil, f.store, 0).Get(context.Background(), item.Recipient, item.Id)
	if err != nil {
		return orStorage(err, ErrClaimConflict)
	}
	if previous.Revision != task.Revision-1 || previous.Owner != task.Owner || previous.Actor != task.Actor ||
		oldItem.Revision != item.Revision-1 || oldItem.TaskId != task.Id || !restartInputAvailable(previous, oldItem) ||
		(item.RequestedBy != task.Owner && !turn.IsServiceInbox(item)) {
		return ErrClaimConflict
	}
	switch task.State {
	case pb.TaskApprovalState_TASK_APPROVAL_STATE_READY:
		if err := f.checkTaskRequeue(previous, task, oldItem, item); err != nil {
			return err
		}
	case pb.TaskApprovalState_TASK_APPROVAL_STATE_RUNNING:
		if previous.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_READY || previous.Continuation != nil || len(previous.Restarts) == 0 ||
			oldItem.Status != pb.InboxStatus_INBOX_STATUS_CLAIMED || item.Status != pb.InboxStatus_INBOX_STATUS_WAITING || oldItem.ClaimedBy != item.ClaimedBy {
			return ErrClaimConflict
		}
	default:
		return errors.New("invalid task restart transition")
	}
	return f.putTaskAdmission(task, item, key)
}

func (f *FSM) checkTaskRequeue(previous, task *pb.TaskApprovalRecord, oldItem, item *pb.BotInboxItem) error {
	if len(task.Restarts) != len(previous.Restarts)+1 || len(task.Restarts) > MaxTaskRestarts ||
		item.Status != pb.InboxStatus_INBOX_STATUS_PENDING {
		return ErrClaimConflict
	}
	audit := task.Restarts[len(task.Restarts)-1]
	effectiveTaskState(previous, audit.RestartedAt.AsTime())
	if !restartCandidate(previous) {
		return ErrClaimConflict
	}
	if _, ok := restartDeadline(oldItem, audit.RestartedAt.AsTime()); !ok {
		return ErrClaimConflict
	}
	inbox := NewInboxService(nil, f.store, DefaultInboxMaxPending)
	consumed, err := inbox.inboxConsumesSlot(oldItem)
	if err != nil {
		return err
	}
	if !consumed {
		pending, err := inbox.countPending(item.Recipient)
		if err != nil {
			return err
		}
		if pending >= inbox.maxPending {
			return ErrInboxFull
		}
	}
	return nil
}
