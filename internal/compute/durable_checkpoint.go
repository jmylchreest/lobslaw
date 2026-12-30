package compute

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jmylchreest/lobslaw/internal/turn"
)

// durableCheckpoint owns a turn's checkpoint sink for one run.
type durableCheckpoint struct {
	sink    turn.CheckpointSink
	retired bool
	logger  *slog.Logger
	turnID  string
}

// settle retires the checkpoint once the run produces an answer or dispatches tools: from
// then on replaying from the last tool round would repeat work. It runs before side effects.
func (c *durableCheckpoint) settle() error {
	if c.sink == nil || c.retired {
		return nil
	}
	if err := c.sink(nil); err != nil {
		return fmt.Errorf("mark turn checkpoint uncertain: %w", err)
	}
	c.retired = true
	return nil
}

// settleThen settles before handing over to next, which has side effects of its own.
func (c *durableCheckpoint) settleThen(resp *ProcessMessageResponse, next func() (*ProcessMessageResponse, error)) (*ProcessMessageResponse, error) {
	if err := c.settle(); err != nil {
		return resp, err
	}
	return next()
}

// finish settles a run that handed back a response (a confirmation pause, a budget stop).
// A failure is backstopped by the journal clearing the checkpoint with the turn's final event.
func (c *durableCheckpoint) finish(result *ProcessMessageResponse, err error) {
	if result != nil && err == nil {
		_ = c.settle()
	}
}

// budgetStop pauses the turn for confirmation once its budget is spent.
func (c *durableCheckpoint) budgetStop(resp *ProcessMessageResponse, messages []Message, on string, state BudgetState) (*ProcessMessageResponse, error) {
	if err := c.settle(); err != nil {
		return resp, err
	}
	resp.NeedsConfirmation = true
	resp.ConfirmationReason = fmt.Sprintf("budget exceeded on %s", on)
	resp.BudgetState = state
	resp.Messages = messages
	return resp, nil
}

// save records a complete tool batch. The checkpoint was retired before the tools ran, so a
// lost save costs only resumability and the turn continues.
func (c *durableCheckpoint) save(ctx context.Context, req ProcessMessageRequest, messages []Message) {
	if err := saveDurableCheckpoint(ctx, c.sink, req, messages); err != nil {
		c.logger.Warn("agent: durable checkpoint save failed; continuing without one", "turn_id", c.turnID, "err", err)
		return
	}
	c.retired = false
}

func saveDurableCheckpoint(ctx context.Context, sink turn.CheckpointSink, req ProcessMessageRequest, messages []Message) error {
	if sink == nil {
		return nil
	}
	// Runtime accumulators include tool discoveries that the original request did not carry.
	req.RoutingFloor = turn.StrongerFloor(req.RoutingFloor, turn.RoutingFloorFrom(ctx))
	req.WorkRestrictions = turn.CombineRestrictions(req.WorkRestrictions, turn.RestrictionsFrom(ctx))
	req.UntrustedExposure = req.UntrustedExposure || turn.ExposureFrom(ctx)
	req.ConnectorProvenance = turn.CombineProvenance(req.ConnectorProvenance, turn.ProvenanceFrom(ctx))
	if err := sink(EncodeContinuation(&TaskContinuation{Request: req, Messages: messages})); err != nil {
		return fmt.Errorf("retain turn checkpoint: %w", err)
	}
	return nil
}

// checkpointedInvocations lists the calls a checkpoint already ran. Their outcome was not
// saved, so each is reported as attempted with an unknown result, never as confirmed work.
func checkpointedInvocations(messages []Message) []ToolInvocation {
	outputs := make(map[string]string)
	for _, m := range messages {
		if m.Role == "tool" && m.ToolCallID != "" {
			outputs[m.ToolCallID] = m.Content
		}
	}
	var calls []ToolInvocation
	for _, m := range messages {
		if m.Role != "assistant" {
			continue
		}
		for _, tc := range m.ToolCalls {
			if output, ok := outputs[tc.ID]; ok {
				calls = append(calls, ToolInvocation{CallID: tc.ID, ToolName: tc.Name, Args: tc.Arguments, Output: output, ExecutionStatus: turn.ReceiptUnknown})
			}
		}
	}
	return calls
}
