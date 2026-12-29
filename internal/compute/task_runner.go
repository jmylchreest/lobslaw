package compute

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// TaskApprovalBackend is shared by local and typed-gRPC adapters. The backend
// must fail closed when durable authority cannot be established.
type TaskApprovalBackend interface {
	GetTaskApproval(context.Context, *pb.GetTaskApprovalRequest) (*pb.GetTaskApprovalResponse, error)
	PauseTaskApproval(context.Context, *pb.PauseTaskApprovalRequest) (*pb.PauseTaskApprovalResponse, error)
	ClaimTaskApproval(context.Context, *pb.ClaimTaskApprovalRequest) (*pb.ClaimTaskApprovalResponse, error)
	FinishTaskApproval(context.Context, *pb.FinishTaskApprovalRequest) (*pb.FinishTaskApprovalResponse, error)
	CheckGrantTaskApproval(context.Context, *pb.CheckGrantTaskApprovalRequest) (*pb.CheckGrantTaskApprovalResponse, error)
}
type TaskAgent interface {
	ResumeFromConfirmation(context.Context, ProcessMessageRequest, []Message) (*ProcessMessageResponse, error)
	TurnIdentityFor(ProcessMessageRequest) turn.Identity
}

// TaskAuthority is reconstructed from current configuration, never the saved
// claims. Tools are rebuilt on the executing node; existing caps are rechecked.
type TaskAuthority struct {
	Claims *types.Claims
	Tools  []Tool
	Caps   BudgetCaps
	Bot    *BotProfile
	// ValidateOriginal resolves the original caller, including bot callers,
	// against current ownership without replacing its claims with the owner's.
	ValidateOriginal func(*types.Claims) error
}
type TaskRunner struct {
	Backend TaskApprovalBackend
	Agent   TaskAgent
	Resolve func(context.Context, string, string) (TaskAuthority, error)
	Review  *ReviewFork
	Inbox   *pb.BotInboxItem // The persisted inbox item, when resuming inbox work.
}

// WithTaskClaimDeadline leaves time to commit before the leader's claim expires.
func WithTaskClaimDeadline(ctx context.Context, task *pb.TaskApprovalRecord) (context.Context, context.CancelFunc) {
	if expiry := task.GetClaimExpiresAt(); expiry != nil {
		return context.WithDeadline(ctx, expiry.AsTime().Add(-TaskCommitTimeout))
	}
	return context.WithCancel(ctx)
}

// PauseTask saves the pending invocation before reporting that work is waiting.
// It accepts the runner's response, never a replacement command from an approval
// callback. The returned metadata intentionally omits the continuation.
func PauseTask(ctx context.Context, backend TaskApprovalBackend, task *pb.TaskApprovalRecord, req ProcessMessageRequest, resp *ProcessMessageResponse) (*pb.TaskApprovalRecord, error) {
	if req.Budget == nil {
		return nil, errors.New("task budget required")
	}
	return pauseTaskWithPolicy(ctx, backend, task, req, resp, req.Budget.Caps())
}

func pauseTaskWithPolicy(ctx context.Context, backend TaskApprovalBackend, task *pb.TaskApprovalRecord, req ProcessMessageRequest, resp *ProcessMessageResponse, policy BudgetCaps) (*pb.TaskApprovalRecord, error) {
	if task == nil || resp == nil || !resp.NeedsConfirmation || backend == nil {
		return nil, errors.New("task pause requires a pending response and durable backend")
	}
	op := &pb.TaskOperation{Summary: resp.ConfirmationReason}
	if resp.ConfirmationAction == "" {
		op.RequiresBudgetExtension = true
	} else {
		tc, idx, ok := pendingToolCall(resp.Messages)
		if !ok || resp.Messages[idx].PreparedToolCall == nil {
			return nil, errors.New("task confirmation has no prepared invocation")
		}
		op.CallId = tc.ID
		op.ToolName = tc.Name
		if tc.CatalogDispatcher != "" {
			op.ToolName = resp.Messages[idx].PreparedToolCall.ToolName
		}
		op.Action = resp.ConfirmationAction
		op.Resource = resp.ConfirmationResource
		op.Grantable = resp.ConfirmationGrantable
		for _, l := range resp.ConfirmationLabels {
			op.Labels = append(op.Labels, string(l))
		}
	}
	req.RoutingFloor = turn.StrongerFloor(req.RoutingFloor, resp.RoutingFloor)
	req.WorkRestrictions = turn.CombineRestrictions(req.WorkRestrictions, resp.WorkRestrictions, task.WorkRestrictions)
	req.UntrustedExposure = req.UntrustedExposure || resp.UntrustedExposure
	req.ConnectorProvenance = resp.ConnectorProvenance
	wire := EncodeContinuation(&TaskContinuation{Request: req, Messages: resp.Messages})
	if !op.RequiresBudgetExtension {
		_, idx, _ := pendingToolCall(resp.Messages)
		if err := turn.ProjectTaskOperation(op, wire.Messages[idx].PreparedToolCall); err != nil {
			return nil, err
		}
	}
	// The response's counters are authoritative, including remote runners whose
	// request budget object did not see the execution.
	wire.SpentUsd = resp.BudgetState.SpendUSD
	wire.ToolCalls = int32(resp.BudgetState.ToolCalls)
	wire.EgressBytes = resp.BudgetState.EgressBytes
	out, err := backend.PauseTaskApproval(ctx, &pb.PauseTaskApprovalRequest{Id: task.Id, Owner: task.Owner, Actor: task.Actor, Revision: task.Revision, ClaimToken: task.ClaimedBy, TurnId: req.TurnID, Operation: op, Continuation: wire, BudgetPolicy: TaskBudgetProto(policy), BudgetLimits: TaskBudgetProto(req.Budget.Caps()), Receipts: taskReceipts(resp.ToolCalls), TranscriptStart: taskTranscriptStart(task, resp)})
	if err != nil {
		return nil, err
	}
	return out.Record, nil
}

// Resume claims a saved checkpoint exactly once and dispatches under live
// authority. Any error after the claim is deliberately not retried: the caller
// cannot generally know whether an external effect already happened.
func (r *TaskRunner) Resume(ctx context.Context, q *pb.ClaimTaskApprovalRequest) (*pb.TaskApprovalRecord, error) {
	if r.Backend == nil || r.Agent == nil || r.Resolve == nil || q == nil {
		return nil, errors.New("task runner requires backend, agent and current authority resolver")
	}
	authority, err := r.Resolve(ctx, q.Owner, q.Actor)
	if err != nil {
		return nil, err
	}
	if authority.Claims == nil {
		return nil, errors.New("task owner no longer has execution authority")
	}
	principal := identity.Principal("")
	if authority.Bot != nil {
		principal = authority.Bot.Principal()
	}
	if id := r.Agent.TurnIdentityFor(ProcessMessageRequest{Claims: authority.Claims, Principal: principal}); id.Principal.String() != q.Actor {
		return nil, errors.New("resolved task actor does not match saved actor")
	}
	claimed, err := r.Backend.ClaimTaskApproval(ctx, q)
	if err != nil {
		return nil, err
	}
	task := claimed.Record
	if task == nil || task.Operation == nil || task.Continuation == nil {
		return nil, errors.New("claimed task has no checkpoint")
	}
	if r.Inbox != nil {
		leg, cancel := WithTaskClaimDeadline(ctx, task)
		defer cancel()
		ctx = leg
	}
	cont, err := DecodeContinuation(task.Continuation, effectiveTaskBudget(authority.Caps, task))
	if err != nil {
		return nil, err
	}
	req := restoredTaskRequest(cont.Request, task)
	if task.Continuation.SharedConversation == nil {
		req.SharedConversation = turn.RestoreSharedConversation(nil, task.PrivateReviewOrigin)
	}
	if authority.ValidateOriginal != nil {
		if err := authority.ValidateOriginal(req.Claims); err != nil {
			return nil, err
		}
	}
	if err := validateResumedTaskBot(req, authority.Bot, task); err != nil {
		return nil, err
	}
	claims, err := restoreTaskClaims(req.Claims, authority.Claims)
	if err != nil {
		return nil, err
	}
	req.Claims = claims
	req.Tools = authority.Tools
	req.Bot = resumedTaskBot(authority.Bot, task)
	req.TurnID = task.TurnId
	// Channel identity is deliberately absent: task grants never borrow the chat
	// where a user happened to click approve.
	scope := turn.TaskScope{ID: task.Id, Owner: task.Owner, Actor: task.Actor, ClaimToken: task.ClaimedBy, CoordinatorConversation: task.CoordinatorConversation}
	ctx = WithReviewInbox(WithTaskExecution(ctx, scope, r.Backend.CheckGrantTaskApproval), r.Inbox, task)
	ctx = context.WithValue(ctx, approvedTaskBudgetKey{}, true)
	if task.Operation.RequiresBudgetExtension {
		if decision := req.Budget.Check(); decision.Exceeded {
			response := &ProcessMessageResponse{NeedsConfirmation: true, ConfirmationReason: "current budget policy requires a fresh extension", Messages: cont.Messages, BudgetState: req.Budget.State()}
			return pauseTaskWithPolicy(ctx, r.Backend, task, req, response, authority.Caps)
		}
	} else {
		if err := checkApprovedPreparedCall(task, cont.Messages); err != nil {
			return nil, err
		}
		ctx = WithTurnApproval(ctx, task.Operation.Action, task.Operation.Resource)
	}
	response, err := r.Agent.ResumeFromConfirmation(ctx, req, cont.Messages)
	if err != nil {
		if response == nil {
			response = &ProcessMessageResponse{}
		}
		return FinishTask(ctx, r.Backend, task, response, err, nil)
	}
	if response == nil {
		return nil, errors.New("task execution returned no result")
	}
	if response.NeedsConfirmation {
		return pauseTaskWithPolicy(ctx, r.Backend, task, req, response, authority.Caps)
	}
	out, err := FinishTask(ctx, r.Backend, task, response, nil, r.Review)
	if err != nil {
		return nil, fmt.Errorf("task result could not be committed; do not automatically replay: %w", err)
	}
	return out, nil
}

// restoreTaskClaims keeps the original subject and scope and retains only
// roles the owner still has. Live policy still runs on resume.
func restoreTaskClaims(original, current *types.Claims) (*types.Claims, error) {
	if original == nil || (!original.ExpiresAt.IsZero() && time.Now().After(original.ExpiresAt)) {
		return nil, errors.New("original task authority is missing or expired")
	}
	claims := *original
	claims.Roles = nil
	for _, role := range original.Roles {
		if slices.Contains(current.Roles, role) {
			claims.Roles = append(claims.Roles, role)
		}
	}
	return &claims, nil
}

func restrictTaskBot(current *BotProfile, saved *pb.Continuation) *BotProfile {
	if current == nil {
		return nil
	}
	profile := *current
	profile.Denied = append(append([]string(nil), profile.Denied...), saved.BotDenied...)
	if len(saved.BotTools) > 0 {
		if len(profile.Tools) == 0 {
			profile.Tools = append([]string(nil), saved.BotTools...)
		} else {
			for _, name := range profile.Tools {
				if !slices.Contains(saved.BotTools, name) {
					profile.Denied = append(profile.Denied, name)
				}
			}
		}
	}
	return &profile
}

func resumedTaskBot(current *BotProfile, task *pb.TaskApprovalRecord) *BotProfile {
	profile := restrictTaskBot(current, task.Continuation)
	if !task.CoordinatorConversation {
		profile = profile.Without("ask_bot")
	}
	return profile
}

// checkApprovedPreparedCall ties an approval to the frozen call the owner saw, so a changed call cannot run under it.
func checkApprovedPreparedCall(task *pb.TaskApprovalRecord, messages []Message) error {
	tc, idx, ok := pendingToolCall(messages)
	if !ok || messages[idx].PreparedToolCall == nil || tc.ID != task.Operation.CallId {
		return errors.New("approved task has no matching prepared call")
	}
	fingerprint, err := turn.PreparedFingerprint(task.Continuation.Messages[idx].PreparedToolCall)
	if err != nil {
		return err
	}
	if task.Operation.PreparedFingerprint == "" {
		return errors.New("this request was made before approvals showed exact parameters; it must be asked for again")
	}
	if task.Operation.PreparedFingerprint != fingerprint {
		return errors.New("approved task prepared call changed")
	}
	return nil
}

func validateResumedTaskBot(req ProcessMessageRequest, current *BotProfile, task *pb.TaskApprovalRecord) error {
	if current != nil && current.Owner != task.Owner {
		return errors.New("task bot ownership changed")
	}
	if current != nil && req.BotID != current.ID {
		return errors.New("saved task bot changed")
	}
	if task.CoordinatorConversation && (current == nil || !current.IsCoordinator) {
		return errors.New("coordinator classification changed; refusing saved owner context")
	}
	return nil
}

// restoredTaskRequest preserves restrictions even if a checkpoint predates the task aggregate.
func restoredTaskRequest(req ProcessMessageRequest, task *pb.TaskApprovalRecord) ProcessMessageRequest {
	req.WorkRestrictions = turn.CombineRestrictions(req.WorkRestrictions, task.WorkRestrictions)
	req.UntrustedExposure = req.UntrustedExposure || task.UntrustedExposure
	req.ConnectorProvenance = turn.CombineProvenance(req.ConnectorProvenance, task.ConnectorProvenance)
	return req
}
