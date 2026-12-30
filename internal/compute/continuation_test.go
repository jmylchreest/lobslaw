package compute

import (
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestRoutingFloorAcrossComputeCodecs(t *testing.T) {
	t.Parallel()

	// Continuation encode/decode must carry the floor across the wire.
	c := &TaskContinuation{
		Request: ProcessMessageRequest{
			Message:      "test",
			RoutingFloor: types.TrustLocal,
		},
		Messages: []Message{{Role: "user", Content: "test"}},
	}
	wire := EncodeContinuation(c)
	if wire.GetRoutingMinTrustTier() != "local" {
		t.Fatalf("continuation did not carry routing floor: got %q", wire.GetRoutingMinTrustTier())
	}
	decoded, err := DecodeContinuation(wire, BudgetCaps{MaxToolCalls: 5})
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if decoded.Request.RoutingFloor != types.TrustLocal {
		t.Fatalf("floor lost across continuation: got %v", decoded.Request.RoutingFloor)
	}

	// Remote request round-trip preserves the floor.
	turnReq := turn.Request{
		Message:      "test",
		RoutingFloor: types.TrustPublic,
		Caps:         turn.BudgetCaps{MaxToolCalls: 10},
	}
	protoReq := requestToProto(turnReq)
	if protoReq.GetRoutingMinTrustTier() != "public" {
		t.Fatalf("request proto did not carry floor: got %q", protoReq.GetRoutingMinTrustTier())
	}
	restoredReq := requestFromProto(protoReq)
	if restoredReq.RoutingFloor != types.TrustPublic {
		t.Fatalf("floor lost in request round-trip: got %v", restoredReq.RoutingFloor)
	}

	// Remote response round-trip preserves the floor.
	turnResp := &turn.Response{
		Reply:        "test",
		RoutingFloor: types.TrustLocal,
	}
	protoResp := responseToProto(turnResp)
	if protoResp.GetRoutingMinTrustTier() != "local" {
		t.Fatalf("response proto did not carry floor: got %q", protoResp.GetRoutingMinTrustTier())
	}
	restoredResp := responseFromProto(protoResp)
	if restoredResp.RoutingFloor != types.TrustLocal {
		t.Fatalf("floor lost in response round-trip: got %v", restoredResp.RoutingFloor)
	}

	// Compute request/response adapters bridge turn.Request/Response to/from ProcessMessageRequest/Response.
	adaptedReq, err := requestFromTurn(turnReq)
	if err != nil {
		t.Fatalf("requestFromTurn failed: %v", err)
	}
	if adaptedReq.RoutingFloor != types.TrustPublic {
		t.Fatalf("floor lost in requestFromTurn: got %v", adaptedReq.RoutingFloor)
	}
	procResp := &ProcessMessageResponse{
		Reply:        "test",
		RoutingFloor: types.TrustLocal,
	}
	adaptedResp := responseToTurn(procResp)
	if adaptedResp.RoutingFloor != types.TrustLocal {
		t.Fatalf("floor lost in responseToTurn: got %v", adaptedResp.RoutingFloor)
	}
}
