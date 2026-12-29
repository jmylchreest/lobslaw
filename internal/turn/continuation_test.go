package turn

import (
	"errors"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/identity"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestContinuationPreservesPreparedInputAndBotIdentity(t *testing.T) {
	t.Parallel()
	const original = `{"command":"original"}`
	prepared := &PreparedToolCall{
		CallID: "call", ToolName: "shell_command", TurnID: "turn",
		OriginalArguments: original, Params: map[string]string{"command": "rewritten"},
		Approvals: []PreparedApproval{{Action: "shell_command", Resource: "rewritten"}},
	}
	in := &Continuation{
		Request: Request{BotID: "specialist", Principal: identity.User("alice"), Spent: BudgetState{ToolCalls: 3}},
		Messages: []Message{
			{Role: "assistant", ToolCalls: []ToolCall{{ID: "call", Name: "shell_command", Arguments: original}}},
			{Role: "tool", ToolCallID: "call", PreparedToolCall: prepared},
		},
	}
	wire := EncodeContinuation(in)
	if wire.Messages[0].ToolCalls[0].Arguments == original {
		t.Fatal("legacy wire arguments lost the prepared input")
	}
	out, err := DecodeContinuation(wire, BudgetCaps{MaxToolCalls: 5})
	if err != nil {
		t.Fatal(err)
	}
	if out.Request.BotID != in.Request.BotID || out.Request.Principal != in.Request.Principal || out.Request.Spent != in.Request.Spent {
		t.Fatalf("identity or consumption lost: %+v", out.Request)
	}
	if out.Messages[0].ToolCalls[0].Arguments != original || out.Messages[1].PreparedToolCall.Params["command"] != "rewritten" || len(out.Messages[1].PreparedToolCall.Approvals) != 1 {
		t.Fatalf("prepared binding lost: %+v", out.Messages)
	}
	wire.Messages[1].PreparedToolCall.Params["command"] = "mutated"
	if prepared.Params["command"] != "rewritten" || out.Messages[1].PreparedToolCall.Params["command"] != "rewritten" {
		t.Fatal("codec aliases trusted prepared parameters")
	}
}

func TestContinuationRoutingFloorRoundTrip(t *testing.T) {
	t.Parallel()
	in := &Continuation{
		Request: Request{BotID: "specialist", Principal: identity.User("alice"), RoutingFloor: types.TrustLocal},
		Messages: []Message{
			{Role: "assistant", ToolCalls: []ToolCall{{ID: "call", Name: "shell_command", Arguments: `{"command":"original"}`}}},
			{Role: "tool", ToolCallID: "call", PreparedToolCall: &PreparedToolCall{CallID: "call", ToolName: "shell_command", OriginalArguments: `{"command":"original"}`, Params: map[string]string{"command": "rewritten"}}},
		},
	}
	wire := EncodeContinuation(in)
	if wire.GetRoutingMinTrustTier() != "local" {
		t.Fatalf("routing floor did not survive the wire: %q", wire.GetRoutingMinTrustTier())
	}
	out, err := DecodeContinuation(wire, BudgetCaps{MaxToolCalls: 5})
	if err != nil {
		t.Fatal(err)
	}
	if out.Request.RoutingFloor != types.TrustLocal {
		t.Fatalf("routing floor lost across the round trip: %v", out.Request.RoutingFloor)
	}
	if out.Request.WorkRestrictions != nil {
		t.Fatalf("round trip invented work restrictions: %v", out.Request.WorkRestrictions)
	}
	if out.Messages[0].ToolCalls[0].Arguments != `{"command":"original"}` || out.Messages[1].PreparedToolCall.Params["command"] != "rewritten" {
		t.Fatalf("prepared binding lost alongside the floor: %+v", out.Messages)
	}

	unset := &Continuation{Request: Request{BotID: "specialist", Principal: identity.User("alice")}}
	emptyWire := EncodeContinuation(unset)
	if emptyWire.GetRoutingMinTrustTier() != "" {
		t.Fatalf("unset floor encoded as %q, want empty", emptyWire.GetRoutingMinTrustTier())
	}
	decoded, err := DecodeContinuation(emptyWire, BudgetCaps{})
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Request.RoutingFloor != types.TrustUnset {
		t.Fatalf("empty floor decoded as %v, want unset", decoded.Request.RoutingFloor)
	}

	if _, err := DecodeContinuation(&pb.Continuation{RoutingMinTrustTier: "bogus"}, BudgetCaps{}); !errors.Is(err, ErrInvalidFloor) {
		t.Fatalf("bogus floor did not fail closed with ErrInvalidFloor: %v", err)
	}
}
