package compute

import (
	"context"
	"errors"
	"log/slog"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/jmylchreest/lobslaw/internal/turn"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// turnTransportKey marks a turn served over RPC, whose caller is gone once the RPC ends.
type turnTransportKey struct{}

// TurnServer serves AgentService on a compute node, using the local
// runner. The peer certificate authenticates the calling NODE. The
// user is the Claims/Principal on the request — never the peer.
type TurnServer struct {
	runner turn.Runner
}

// NewTurnServer wraps a local runner as AgentService. Nil runner is
// refused at each RPC rather than at construction so a mis-wired
// node still answers Ping.
func NewTurnServer(runner turn.Runner) *TurnServer {
	return &TurnServer{runner: runner}
}

func (s *TurnServer) Ping(ctx context.Context, _ *lobslawv1.PingRequest) (*lobslawv1.PingResponse, error) {
	if s == nil || s.runner == nil {
		return nil, status.Error(codes.FailedPrecondition, "this node has no local compute")
	}
	if err := grpc.SetHeader(ctx, metadata.Pairs(routingFloorCapability, routingFloorCapabilityVersion)); err != nil {
		slog.WarnContext(ctx, "compute: cannot advertise routing floor capability", "error", err)
		return nil, status.Error(codes.Internal, "compute capability unavailable")
	}
	return &lobslawv1.PingResponse{}, nil
}

func (s *TurnServer) RunTurn(ctx context.Context, req *lobslawv1.RunTurnRequest) (*lobslawv1.RunTurnResponse, error) {
	runner, err := s.ready()
	if err != nil {
		return nil, err
	}
	turnReq, err := authenticatedRequest(req)
	if err != nil {
		return nil, err
	}
	resp, err := runner.Run(context.WithValue(ctx, turnTransportKey{}, true), turnReq)
	if err != nil {
		return nil, turnStatus(ctx, "run turn", err)
	}
	return responseToProto(resp), nil
}

func (s *TurnServer) ResumeTurn(ctx context.Context, req *lobslawv1.ResumeTurnRequest) (*lobslawv1.ResumeTurnResponse, error) {
	runner, err := s.ready()
	if err != nil {
		return nil, err
	}
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "resume request required")
	}
	turnReq, err := authenticatedRequest(req.Request)
	if err != nil {
		return nil, err
	}
	var prior []turn.Message
	for _, m := range req.Prior {
		prior = append(prior, messageFromProto(m))
	}
	ctx = context.WithValue(ctx, turnTransportKey{}, true)
	ctx = turn.WithTurnApproval(ctx, req.ApprovalAction, req.ApprovalResource)
	resp, err := runner.Resume(ctx, turnReq, prior)
	if err != nil {
		return nil, turnStatus(ctx, "resume turn", err)
	}
	return &lobslawv1.ResumeTurnResponse{Response: responseToProto(resp)}, nil
}

func (s *TurnServer) ready() (turn.Runner, error) {
	if s == nil || s.runner == nil {
		return nil, status.Error(codes.FailedPrecondition, "this node has no local compute")
	}
	return s.runner, nil
}

// turnStatus reports a failed turn. One ended by the RPC's own deadline or
// cancellation keeps that code, which the server may see before the client does.
func turnStatus(ctx context.Context, op string, err error) error {
	if ctx.Err() != nil && (errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)) {
		return status.FromContextError(ctx.Err()).Err()
	}
	return status.Errorf(codes.Internal, "%s: %v", op, err)
}

// authenticatedRequest rebuilds a turn from the wire request and
// refuses an empty user. The peer certificate authenticates the
// calling node and is never substituted for Claims — that would grant
// the unrestricted audience to a machine identity.
func authenticatedRequest(req *lobslawv1.RunTurnRequest) (turn.Request, error) {
	if req == nil || req.Claims == nil || req.Claims.UserId == "" {
		return turn.Request{}, status.Error(codes.InvalidArgument,
			"claims.user_id is required — the peer node is not the user")
	}
	if _, err := turn.RoutingFloorWire(req.GetRoutingMinTrustTier()); err != nil {
		return turn.Request{}, status.Error(codes.InvalidArgument,
			"routing_min_trust_tier is not a known trust tier")
	}
	return requestFromProto(req), nil
}
