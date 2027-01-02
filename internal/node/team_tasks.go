package node

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/ids"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type teamTaskRunner struct{ n *Node }

type teamTaskOrigin struct {
	coordinatorConversation bool
	privateReview           bool
	selfContainedInbox      bool
}

func (n *Node) botTaskStarter() func(context.Context, turn.Request) (*pb.TaskApprovalRecord, error) {
	if !gateComputeTeams(n.cfg) || n.agent == nil || n.inboxSvc == nil {
		return nil
	}
	return n.startBotChatTask
}

func (n *Node) startBotChatTask(ctx context.Context, request turn.Request) (*pb.TaskApprovalRecord, error) {
	profile, err := botResolverOrNil(n.botSvc).ResolveBot(ctx, request.BotID)
	if err != nil {
		return nil, err
	}
	leg, cancel := context.WithTimeout(ctx, n.cfg.ComputeTeams.WithDefaults().WorkTimeout)
	defer cancel()
	req := compute.ProcessMessageRequest{WorkRestrictions: request.WorkRestrictions, UntrustedExposure: request.UntrustedExposure || turn.MessagesExposure(request.ConversationHistory), ConnectorProvenance: turn.CombineProvenance(request.ConnectorProvenance, turn.MessagesProvenance(request.ConversationHistory)), Bot: profile, BotID: request.BotID, Claims: request.Claims, Principal: profile.Principal(), Message: request.Message, TurnID: request.TurnID, SharedConversation: request.SharedConversation}
	if profile.IsCoordinator {
		req.ConversationHistory = append(req.ConversationHistory, request.ConversationHistory...)
		history, err := n.coordinatorTaskHistory(profile.Owner, profile.ID)
		if err != nil {
			return nil, err
		}
		req.ConversationHistory = append(req.ConversationHistory, history...)
		req.ConversationSummary, req.Channel, req.ChannelID = request.ConversationSummary, request.Channel, request.ChannelID
	}
	var item *pb.BotInboxItem
	if request.Channel == "bot" && request.ChannelID == request.BotID {
		item = &pb.BotInboxItem{WorkRestrictions: req.WorkRestrictions, Recipient: req.BotID, Sender: operatorInboxSender, RequestedBy: profile.Owner, Kind: pb.InboxKind_INBOX_KIND_TASK, Body: req.Message, OriginTurnId: request.TurnID, SharedConversation: new(request.SharedConversation), UntrustedExposure: request.UntrustedExposure, ExposureClassified: true, ConnectorProvenance: request.ConnectorProvenance}
	}
	origin := teamTaskOrigin{
		coordinatorConversation: profile.IsCoordinator,
		privateReview:           request.Channel != "" && !request.SharedConversation,
	}
	response, err := n.startTask(leg, req, item, origin, nil)
	if err != nil && response == nil {
		return nil, err
	}
	task, err := n.taskApprovalAPI().GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Id: response.TaskID, Owner: profile.Owner})
	if err != nil {
		return nil, err
	}
	return task.Record, nil
}

func (r teamTaskRunner) RunToolCallLoop(ctx context.Context, req compute.ProcessMessageRequest) (*compute.ProcessMessageResponse, error) {
	return r.n.startTeamTask(ctx, req, nil)
}

// resolveTeamAuthority uses the current bot record and operator-declared roles.
// Saved JWT roles are only an upper bound, never today's source of authority.
func (n *Node) resolveTeamAuthority(ctx context.Context, owner, actor string) (compute.TaskAuthority, error) {
	if !strings.HasPrefix(actor, "bot:") || !strings.HasPrefix(owner, "user:") || n.botSvc == nil {
		return compute.TaskAuthority{}, errors.New("team task requires an owned bot")
	}
	profile, err := botResolverOrNil(n.botSvc).ResolveBot(ctx, strings.TrimPrefix(actor, "bot:"))
	if err != nil {
		return compute.TaskAuthority{}, err
	}
	if profile.Owner != owner {
		return compute.TaskAuthority{}, errors.New("task bot ownership changed")
	}
	userID := strings.TrimPrefix(owner, "user:")
	if len(n.cfg.Users) > 0 {
		found := false
		for _, user := range n.cfg.Users {
			found = found || identity.User(user.ID).String() == owner
		}
		if !found {
			return compute.TaskAuthority{}, errors.New("task owner is no longer configured")
		}
	}
	budget, err := compute.NewTurnBudget(compute.FromLimits(n.cfg.Compute.Limits))
	if err != nil {
		return compute.TaskAuthority{}, err
	}
	budget.Tighten(profile.Caps)
	return compute.TaskAuthority{Claims: &types.Claims{UserID: userID, Roles: n.resolveUserRoles(userID)}, Bot: profile, Caps: budget.Caps(), ValidateOriginal: func(claims *types.Claims) error { return n.validateTeamClaims(ctx, owner, claims) }}, nil
}

func (n *Node) validateTeamClaims(ctx context.Context, owner string, claims *types.Claims) error {
	if claims == nil || (!claims.ExpiresAt.IsZero() && time.Now().After(claims.ExpiresAt)) {
		return errors.New("original task authority is missing or expired")
	}
	if after, ok := strings.CutPrefix(claims.UserID, "bot:"); ok {
		caller, err := botResolverOrNil(n.botSvc).ResolveBot(ctx, after)
		if err != nil {
			return err
		}
		if caller.Owner == owner {
			return nil
		}
	} else if n.identityResolver().Resolve(claims.UserID).String() == owner {
		return nil
	}
	return errors.New("original task caller no longer belongs to this owner")
}

func (n *Node) startTeamTask(ctx context.Context, req compute.ProcessMessageRequest, item *pb.BotInboxItem) (*compute.ProcessMessageResponse, error) {
	caller, _ := turn.IdentityFrom(ctx)
	privateOrigin := caller.Channel != "" && !caller.Shared
	if item != nil {
		privateOrigin = item.PrivateReviewOrigin && (item.Kind == pb.InboxKind_INBOX_KIND_TASK || item.Kind == pb.InboxKind_INBOX_KIND_QUESTION)
	}
	// Only the inbox drain supplies an item here. It builds the initial
	// request from the queued assignment, with no conversation context.
	origin := teamTaskOrigin{privateReview: privateOrigin, selfContainedInbox: item.GetKind() == pb.InboxKind_INBOX_KIND_TASK}
	return n.startTask(ctx, req, item, origin, nil)
}

func (n *Node) startTask(ctx context.Context, req compute.ProcessMessageRequest, item *pb.BotInboxItem, origin teamTaskOrigin, existing *pb.ClaimTaskApprovalResponse) (*compute.ProcessMessageResponse, error) {
	caller, _ := turn.IdentityFrom(ctx)
	req.SharedConversation = req.SharedConversation || caller.Shared
	if n.cfg.RestoreMode || !n.teamContractActive() || n.agent == nil || n.inboxSvc == nil || req.Bot == nil || req.Claims == nil {
		return nil, errors.New("team task runner is not wired or lacks authority")
	}
	actor, owner := req.Bot.Principal().String(), req.Bot.Owner
	live, err := n.resolveTeamAuthority(ctx, owner, actor)
	if err != nil {
		return nil, err
	}
	if err := live.ValidateOriginal(req.Claims); err != nil {
		return nil, err
	}
	claims := *req.Claims
	claims.Roles = slices.DeleteFunc(slices.Clone(claims.Roles), func(role string) bool { return !slices.Contains(live.Claims.Roles, role) })
	req.Claims = &claims
	if req.Budget == nil {
		req.Budget, err = compute.NewTurnBudget(live.Caps)
		if err != nil {
			return nil, err
		}
	}
	req.Budget.Tighten(live.Caps)
	if existing != nil {
		req.Budget.Tighten(compute.TaskBudgetCaps(existing.Record.BudgetPolicy))
	}
	if !origin.coordinatorConversation {
		req.Bot = req.Bot.Without("ask_bot")
	}
	req.Principal = req.Bot.Principal()
	if req.TurnID == "" {
		req.TurnID = ids.New()
	}
	backend := n.taskApprovalAPI()
	if item == nil {
		body := req.Message
		if req.DelegatedQuestion != "" {
			body = req.DelegatedQuestion
		}
		item = &pb.BotInboxItem{WorkRestrictions: req.WorkRestrictions, Recipient: req.BotID, Sender: caller.Principal.String(), RequestedBy: owner, Kind: pb.InboxKind_INBOX_KIND_QUESTION, Body: body, OriginTurnId: caller.BotChatTurnID(), SharedConversation: new(req.SharedConversation), UntrustedExposure: req.UntrustedExposure, ConnectorProvenance: req.ConnectorProvenance}
	}
	req.WorkRestrictions = turn.CombineRestrictions(turn.RestrictionsFrom(ctx), req.WorkRestrictions, turn.InboxRestrictions(item))
	item.WorkRestrictions = req.WorkRestrictions
	req.UntrustedExposure = req.UntrustedExposure || item.UntrustedExposure
	req.ConnectorProvenance = turn.CombineProvenance(req.ConnectorProvenance, item.ConnectorProvenance)
	item.UntrustedExposure = item.UntrustedExposure || req.UntrustedExposure
	item.ConnectorProvenance = req.ConnectorProvenance
	req.SharedConversation = req.SharedConversation || turn.RestoreSharedConversation(item.SharedConversation, item.PrivateReviewOrigin)
	item.SharedConversation = new(req.SharedConversation)
	var task *pb.TaskApprovalRecord
	if existing != nil {
		task, item = existing.Record, existing.Inbox
	} else {
		if item.TaskClaims == nil {
			item.TaskClaims = turn.ClaimsToProto(req.Claims)
		}
		create := &pb.CreateTaskApprovalRequest{
			Owner: owner, Actor: actor, ParentId: compute.TaskIDFrom(ctx), Inbox: item, InboxMaxPending: n.inboxSvc.AdmissionLimit(),
			CoordinatorConversation: origin.coordinatorConversation, PrivateReviewOrigin: origin.privateReview && !req.SharedConversation,
			SelfContainedInbox: origin.selfContainedInbox, BudgetPolicy: compute.TaskBudgetProto(req.Budget.Caps()),
		}
		// Each tool checks the durable task deadline, including during the initial
		// leg. An original token expiring sooner must shorten that authority too.
		if !claims.ExpiresAt.IsZero() && time.Until(claims.ExpiresAt) < memory.TaskApprovalTTL {
			create.ExpiresAt = timestamppb.New(claims.ExpiresAt)
		}
		created, err := backend.CreateTaskApproval(ctx, create)
		if err != nil {
			return nil, err
		}
		task, item = created.Record, created.Inbox
	}
	return n.runInitialTeamTask(ctx, req, item, task)
}

func (n *Node) runInitialTeamTask(ctx context.Context, req compute.ProcessMessageRequest, item *pb.BotInboxItem, task *pb.TaskApprovalRecord) (*compute.ProcessMessageResponse, error) {
	backend := n.taskApprovalAPI()
	task.TurnId = req.TurnID
	if item == nil {
		return nil, errors.New("task backend did not atomically admit work")
	}
	req.WorkRestrictions = turn.CombineRestrictions(req.WorkRestrictions, task.WorkRestrictions, item.WorkRestrictions)
	ctx, cancel := compute.WithTaskClaimDeadline(ctx, task)
	defer cancel()
	ctx = compute.WithTaskExecution(ctx, turn.TaskScope{ID: task.Id, Owner: task.Owner, Actor: task.Actor, ClaimToken: task.ClaimedBy, CoordinatorConversation: task.CoordinatorConversation}, backend.CheckGrantTaskApproval)
	response, err := n.agent.RunToolCallLoop(compute.WithReviewInbox(ctx, item, task), req)
	if err != nil {
		if response == nil {
			response = &compute.ProcessMessageResponse{}
		}
		response.TaskID = task.Id
		commitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), compute.TaskCommitTimeout)
		defer cancel()
		unknown, saveErr := compute.FinishTask(commitCtx, backend, task, response, err, nil)
		if saveErr == nil {
			saveErr = n.reconcileTeamTask(commitCtx, item, unknown)
		}
		return response, errors.Join(fmt.Errorf("task %s outcome may be uncertain: %w", task.Id, err), saveErr)
	}
	response.TaskID = task.Id
	if response.NeedsConfirmation {
		_, err = compute.PauseTask(ctx, backend, task, req, response)
		return response, err
	}
	finished, err := compute.FinishTask(ctx, backend, task, response, nil, n.reviewFork)
	if err != nil {
		return nil, err
	}
	return response, n.reconcileTeamTask(ctx, item, finished)
}

// A restarted inbox item is claimed by the normal queue. Its task claim and
// transition back to WAITING commit together before the runner invokes tools.
func (n *Node) runRestartedInboxTask(ctx context.Context, item *pb.BotInboxItem, req compute.ProcessMessageRequest) error {
	backend := n.taskApprovalAPI()
	owner, actor := req.Bot.Owner, req.Bot.Principal().String()
	got, err := backend.GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Id: item.TaskId, Owner: owner})
	if err != nil {
		return err
	}
	task := got.Record
	if task.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_READY {
		return n.reconcileTeamTask(ctx, item, task)
	}
	budget, err := compute.NewTurnBudget(compute.FromLimits(n.cfg.Compute.Limits))
	if err != nil {
		return err
	}
	budget.Tighten(req.Bot.Caps)
	req.Budget = budget
	claimed, err := backend.ClaimTaskApproval(ctx, &pb.ClaimTaskApprovalRequest{
		Id: task.Id, Owner: owner, Actor: actor, Revision: task.Revision, ClaimedInbox: item,
		BudgetPolicy: compute.TaskBudgetProto(budget.Caps()),
	})
	if err != nil {
		return err
	}
	task = claimed.Record
	response, runErr := n.startTask(ctx, req, claimed.Inbox, teamTaskOrigin{}, claimed)
	if runErr == nil || response != nil {
		return runErr
	}
	// Preflight failures must release the execution claim and project the
	// failure just like errors after the tool loop has begun.
	commitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), compute.TaskCommitTimeout)
	defer cancel()
	unknown, saveErr := compute.FinishTask(commitCtx, backend, task, &compute.ProcessMessageResponse{}, runErr, nil)
	if saveErr == nil {
		saveErr = n.reconcileTeamTask(commitCtx, claimed.Inbox, unknown)
	}
	return errors.Join(runErr, saveErr)
}

// The queue is the scheduler; TaskApprovalService is the sole execution fence.
// Waiting items release their worker and are discoverable through the owner API.
func (n *Node) resumeTeamTasks(ctx context.Context, recipient string) error {
	items, err := n.inboxSvc.List(ctx, recipient, memory.InboxFilter{Statuses: []pb.InboxStatus{pb.InboxStatus_INBOX_STATUS_WAITING}})
	if err != nil {
		return err
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if item.TaskId == "" || item.RequestedBy == "" {
			continue
		}
		backend := n.taskApprovalAPI()
		owner := item.RequestedBy
		if turn.IsServiceInbox(item) {
			profile, err := botResolverOrNil(n.botSvc).ResolveBot(ctx, recipient)
			if err != nil {
				return err
			}
			owner = profile.Owner
		}
		got, err := backend.GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Id: item.TaskId, Owner: owner})
		if err != nil {
			return err
		}
		task := got.Record
		// A fresh attempt must be claimed from the requeued inbox, never as a checkpoint.
		if task.State == pb.TaskApprovalState_TASK_APPROVAL_STATE_READY && len(task.Restarts) > 0 && task.Operation == nil {
			continue
		}
		if task.State == pb.TaskApprovalState_TASK_APPROVAL_STATE_READY {
			runner := compute.TaskRunner{Backend: backend, Agent: n.agent, Resolve: n.resolveTeamAuthority, Review: n.reviewFork, Inbox: item}
			leg, cancel := context.WithTimeout(ctx, n.cfg.ComputeTeams.WithDefaults().WorkTimeout)
			task, err = runner.Resume(leg, &pb.ClaimTaskApprovalRequest{Id: task.Id, Owner: task.Owner, Actor: task.Actor, Revision: task.Revision})
			cancel()
			if err != nil {
				return err
			}
		}
		if err := n.reconcileTeamTask(ctx, item, task); err != nil {
			return err
		}
	}
	return nil
}

func (n *Node) reconcileTeamTask(ctx context.Context, item *pb.BotInboxItem, task *pb.TaskApprovalRecord) error {
	outcome := memory.InboxOutcome{WorkRestrictions: task.WorkRestrictions, UntrustedExposure: task.UntrustedExposure, ConnectorProvenance: task.ConnectorProvenance, ClaimRevision: item.Revision, Claimer: item.ClaimedBy, Result: task.Result, SessionID: task.SessionId, CostUSD: task.GetBudgetSpent().GetSpendUsd()}
	for _, receipt := range task.Receipts {
		if receipt.ExecutionStatus == turn.ReceiptExecuted && !slices.Contains(outcome.ToolsUsed, receipt.ToolName) {
			outcome.ToolsUsed = append(outcome.ToolsUsed, receipt.ToolName)
		}
	}
	switch task.State {
	case pb.TaskApprovalState_TASK_APPROVAL_STATE_COMPLETED:
		if strings.HasPrefix(item.Sender, "schedule:hearth-") && scheduledRunFailed(task.Receipts) {
			outcome.Err = errors.New("scheduled request could not be completed; review the task before trying again")
		}
	case pb.TaskApprovalState_TASK_APPROVAL_STATE_OUTCOME_UNKNOWN:
		if task.Recoverable {
			return nil
		}
		outcome.Err = errors.New("execution outcome uncertain; no recoverable checkpoint; see task approvals")
	case pb.TaskApprovalState_TASK_APPROVAL_STATE_DENIED, pb.TaskApprovalState_TASK_APPROVAL_STATE_EXPIRED, pb.TaskApprovalState_TASK_APPROVAL_STATE_CANCELLED:
		outcome.Err = fmt.Errorf("task %s: %s", task.Id, task.State)
	default:
		return nil
	}
	_, err := n.inboxSvc.Resolve(ctx, item.Recipient, item.Id, outcome)
	return err
}

// scheduledRunFailed judges a run by its last executed call, so a run that recovered from an earlier failed call still counts as done.
func scheduledRunFailed(receipts []*pb.TurnToolInvocation) bool {
	for _, receipt := range slices.Backward(receipts) {
		if receipt.ExecutionStatus == turn.ReceiptExecuted {
			return receipt.ExitCode != 0 || receipt.Error != ""
		}
	}
	return false
}
