package node

import (
	"context"
	"errors"
	"slices"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func (n *Node) webhookTaskOwner() string {
	var operators []string
	for _, user := range n.cfg.Users {
		if slices.Contains(user.Roles, identity.RoleOperator) {
			operators = append(operators, user.ID)
		}
	}
	return identity.UniqueOperator(operators).String()
}

func (n *Node) wireWebhookTasks(cfg *gateway.WebhookConfig, runner turn.Runner) {
	// Remote conversation transport cannot carry a task execution claim safely.
	if n.agent == nil || runner != n.agent || n.webhookTaskOwner() == "" {
		return
	}
	claims := &types.Claims{UserID: "webhook:" + cfg.Name, Scope: cfg.Scope}
	if claims.Scope == "" {
		claims.Scope = "webhook"
	}
	actor := n.agent.TurnIdentityFor(compute.ProcessMessageRequest{Claims: claims}).Principal.String()
	authority := func(_ context.Context, owner, subject string) (compute.TaskAuthority, error) {
		if n.cfg.RestoreMode || owner == "" || owner != n.webhookTaskOwner() || subject != actor {
			return compute.TaskAuthority{}, errors.New("webhook approval authority unavailable")
		}
		return compute.TaskAuthority{Claims: claims, Caps: compute.FromComputeConfig(n.cfg.Compute), ValidateOriginal: func(saved *types.Claims) error {
			if saved == nil || saved.UserID != claims.UserID || saved.Scope != claims.Scope || len(saved.Roles) != 0 {
				return errors.New("saved webhook authority changed")
			}
			return nil
		}}, nil
	}
	cfg.StartTask = func(ctx context.Context, request turn.Request) (*pb.TaskApprovalRecord, error) {
		owner := n.webhookTaskOwner()
		live, err := authority(ctx, owner, actor)
		if err != nil {
			return nil, err
		}
		budget, err := compute.NewTurnBudget(live.Caps)
		if err != nil {
			return nil, err
		}
		req := compute.ProcessMessageRequest{Message: request.Message, Claims: claims, TurnID: request.TurnID, Budget: budget, SkipEpisodicIngest: request.SkipEpisodicIngest}
		backend := n.taskApprovalAPI()
		created, err := backend.CreateTaskApproval(ctx, &pb.CreateTaskApprovalRequest{Owner: owner, Actor: actor})
		if err != nil {
			return nil, err
		}
		task := created.Record
		task.TurnId = req.TurnID
		ctx = compute.WithTaskExecution(ctx, turn.TaskScope{ID: task.Id, Owner: owner, Actor: actor, ClaimToken: task.ClaimedBy}, backend.CheckGrantTaskApproval)
		response, runErr := n.agent.RunToolCallLoop(ctx, req)
		if response == nil {
			response = &compute.ProcessMessageResponse{}
		}
		if runErr != nil || !response.NeedsConfirmation {
			return compute.FinishTask(ctx, backend, task, response, runErr, nil)
		}
		webhookOnceOnly(response)
		return compute.PauseTask(ctx, backend, task, req, response)
	}
	cfg.TaskOutcome = func(ctx context.Context, id string) (*pb.TaskApprovalRecord, error) {
		owner := n.webhookTaskOwner()
		if _, err := authority(ctx, owner, actor); err != nil {
			return nil, err
		}
		backend := n.taskApprovalAPI()
		got, err := backend.GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Id: id, Owner: owner})
		if err != nil {
			return nil, err
		}
		task := got.Record
		if task.Actor != actor {
			return nil, status.Error(codes.NotFound, "webhook task not found")
		}
		if task.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_READY {
			return task, nil
		}
		runner := compute.TaskRunner{Backend: backend, Agent: webhookTaskAgent{Agent: n.agent, skipIngest: cfg.SkipEpisodicIngest}, Resolve: authority}
		return runner.Resume(ctx, &pb.ClaimTaskApprovalRequest{Id: id, Owner: owner, Actor: actor, Revision: task.Revision})
	}
}

type webhookTaskAgent struct {
	*compute.Agent
	skipIngest bool
}

func (a webhookTaskAgent) ResumeFromConfirmation(ctx context.Context, req compute.ProcessMessageRequest, messages []compute.Message) (*compute.ProcessMessageResponse, error) {
	req.SkipEpisodicIngest = req.SkipEpisodicIngest || a.skipIngest
	response, err := a.Agent.ResumeFromConfirmation(ctx, req, messages)
	webhookOnceOnly(response)
	return response, err
}

func webhookOnceOnly(response *compute.ProcessMessageResponse) {
	// Webhook decisions approve one invocation, never a reusable operation or risk category.
	if response != nil {
		response.ConfirmationGrantable = false
		response.ConfirmationLabels = nil
	}
}
