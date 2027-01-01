package turn

import (
	"maps"
	"slices"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

const (
	ReceiptExecuted         = "executed"
	ReceiptRefused          = "refused"
	ReceiptApprovalRequired = "approval_required"
	ReceiptBudgetRequired   = "budget_required"
	ReceiptUnknown          = "outcome_unknown"
)

// RoleCheckpoint marks a note the agent saved during a turn. Providers receive it
// as a user message, but nobody typed it, so it must never be shown as one.
const RoleCheckpoint = "checkpoint"

// RoleContinuation marks a prompt the agent added to continue a review.
// Providers receive it as a user message.
const RoleContinuation = "continuation"

// Message is one turn in a conversation. Role + content match
// OpenAI's shape; ToolCalls / ToolCallID are populated for the
// tool-calling round-trip.
type Message struct {
	UntrustedExposure   bool                   `json:"-"`
	ConnectorProvenance pb.ConnectorProvenance `json:"-"`
	// Retained turn identity lets edits remove tool messages without exposing it to providers.
	TurnID string `json:"-"`
	// Seq marks a retained transcript row, whose removal requires coverage.
	Seq uint64 `json:"-"`
	// Role is one of "system" | "user" | "assistant" | "tool" | RoleCheckpoint | RoleContinuation.
	Role string

	// Content is the text of the message. For role="tool" this is
	// the tool's output, typically wrapped in untrusted delimiters
	// before being placed here.
	Content string

	// ToolCalls is populated on assistant messages that requested
	// one or more tool invocations.
	ToolCalls []ToolCall

	// ToolCallID is populated on tool-result messages (role="tool")
	// and correlates to the originating assistant ToolCall.ID.
	ToolCallID string
	// PreparedToolCall is trusted continuation metadata, never provider input.
	PreparedToolCall *PreparedToolCall         `json:"-"`
	Approvals        []*pb.ConsoleConfirmation `json:"-"`
	BudgetPending    bool                      `json:"-"`
}

// PreparedToolCall freezes effective input while a confirmation waits.
// Saved answers never override current policy denials or safety checks.
type PreparedToolCall struct {
	DispatchKind      string
	CallID            string
	ToolName          string
	TurnID            string
	OriginalArguments string
	Params            map[string]string
	Approvals         []PreparedApproval
}

// PreparedApproval records an answered gate for this exact prepared call only.
type PreparedApproval struct {
	Action   string
	Resource string
}

func (p *PreparedToolCall) Clone() *PreparedToolCall {
	if p == nil {
		return nil
	}
	next := *p
	next.Params = maps.Clone(p.Params)
	next.Approvals = slices.Clone(p.Approvals)
	return &next
}

// ToolCall is the model's request to invoke a tool. ID is the
// round-trip correlation identifier (assistant says "call X with
// args"; the subsequent tool-role message carries ID matching).
type ToolCall struct {
	ID        string
	Name      string
	Arguments string

	// CatalogDispatcher binds a wire call to its dispatcher kind on replay.
	CatalogDispatcher string `json:"-"`
}

// ToolInvocation records one tool call's lifecycle within a turn.
type ToolInvocation struct {
	ExecutionStatus string
	CallID          string
	ToolName        string
	Args            string
	Output          string
	ExitCode        int
	Error           string
}
