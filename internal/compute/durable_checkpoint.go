package compute

import (
	"context"
	"fmt"

	"github.com/jmylchreest/lobslaw/internal/turn"
)

func saveDurableCheckpoint(ctx context.Context, sink turn.CheckpointSink, req ProcessMessageRequest, messages []Message) error {
	if sink == nil {
		return nil
	}
	// Runtime accumulators include tool discoveries that the original request did not carry.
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
