package compute

import (
	"context"

	"github.com/jmylchreest/lobslaw/internal/turn"
)

// Adapt returns agent as a turn.Runner. Nil stays nil so a node
// without compute still constructs the HTTP surface.
func Adapt(agent *Agent) turn.Runner {
	if agent == nil {
		return nil
	}
	return agent
}

func (a *Agent) Run(ctx context.Context, req turn.Request) (*turn.Response, error) {
	creq, err := requestFromTurn(req)
	if err != nil {
		return nil, err
	}
	resp, err := a.RunToolCallLoop(ctx, creq)
	return responseToTurn(resp), err
}

func (a *Agent) Resume(ctx context.Context, req turn.Request, prior []turn.Message) (*turn.Response, error) {
	creq, err := requestFromTurn(req)
	if err != nil {
		return nil, err
	}
	// A checkpoint resume keeps its caps; only a just-approved confirmation relaxes them.
	if creq.Budget != nil && !creq.checkpointResume {
		creq.Budget.Relax()
	}
	resp, err := a.ResumeFromConfirmation(ctx, creq, prior)
	return responseToTurn(resp), err
}

func requestFromTurn(req turn.Request) (ProcessMessageRequest, error) {
	budget, err := NewTurnBudget(req.Caps)
	if err != nil {
		return ProcessMessageRequest{}, err
	}
	budget.Restore(req.Spent)
	return ProcessMessageRequest{
		Message:             req.Message,
		Claims:              req.Claims,
		checkpointResume:    req.CheckpointResume,
		Principal:           req.Principal,
		TurnID:              req.TurnID,
		Channel:             req.Channel,
		ChannelID:           req.ChannelID,
		SharedConversation:  req.SharedConversation,
		WorkRestrictions:    req.WorkRestrictions,
		UntrustedExposure:   req.UntrustedExposure,
		ConnectorProvenance: req.ConnectorProvenance,
		Hint:                Hint(req.Hint),
		UserTimezone:        req.UserTimezone,
		SystemPrompt:        req.SystemPrompt,
		Model:               req.Model,
		Budget:              budget,
		ConversationHistory: req.ConversationHistory,
		ConversationSummary: req.ConversationSummary,
		RecalledContext:     req.RecalledContext,
		Attachments:         req.Attachments,
		BotID:               req.BotID,
		SkipEpisodicIngest:  req.SkipEpisodicIngest,
		RoutingFloor:        req.RoutingFloor,
	}, nil
}

func responseToTurn(resp *ProcessMessageResponse) *turn.Response {
	if resp == nil {
		return nil
	}
	calls := make([]turn.ToolInvocation, len(resp.ToolCalls))
	for i, c := range resp.ToolCalls {
		calls[i] = turn.ToolInvocation{CallID: c.CallID, ToolName: c.ToolName, Args: c.Args, Output: c.Output, ExitCode: c.ExitCode, Error: c.Error, ExecutionStatus: c.ExecutionStatus}
	}
	return &turn.Response{
		Reply:                      resp.Reply,
		ContextUsage:               resp.ContextUsage,
		WorkRestrictions:           resp.WorkRestrictions,
		UntrustedExposure:          resp.UntrustedExposure,
		ConnectorProvenance:        resp.ConnectorProvenance,
		ToolCalls:                  calls,
		Attachments:                resp.Attachments,
		Messages:                   resp.Messages,
		TurnStartIndex:             resp.TurnStartIndex,
		BudgetState:                resp.BudgetState,
		NeedsConfirmation:          resp.NeedsConfirmation,
		ConfirmationAction:         resp.ConfirmationAction,
		ConfirmationResource:       resp.ConfirmationResource,
		ConfirmationGrantable:      resp.ConfirmationGrantable,
		ConfirmationAlwaysWithheld: resp.ConfirmationAlwaysWithheld,
		ConfirmationLabels:         resp.ConfirmationLabels,
		ConfirmationReason:         resp.ConfirmationReason,
		ConfirmationPreview:        resp.ConfirmationPreview,
		RoutingFloor:               resp.RoutingFloor,
	}
}
