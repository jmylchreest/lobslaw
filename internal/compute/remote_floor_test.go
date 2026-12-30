package compute

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/jmylchreest/lobslaw/internal/turn"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// mockRPCClient returns a fixed response so RemoteRunner's guard runs without a server.
type mockRPCClient struct {
	response *lobslawv1.RunTurnResponse
}

func (m *mockRPCClient) RunTurn(ctx context.Context, in *lobslawv1.RunTurnRequest, opts ...grpc.CallOption) (*lobslawv1.RunTurnResponse, error) {
	return m.response, nil
}

func (m *mockRPCClient) ResumeTurn(ctx context.Context, in *lobslawv1.ResumeTurnRequest, opts ...grpc.CallOption) (*lobslawv1.ResumeTurnResponse, error) {
	return &lobslawv1.ResumeTurnResponse{Response: m.response}, nil
}

func (m *mockRPCClient) Ping(ctx context.Context, in *lobslawv1.PingRequest, opts ...grpc.CallOption) (*lobslawv1.PingResponse, error) {
	for _, opt := range opts {
		if header, ok := opt.(grpc.HeaderCallOption); ok {
			*header.HeaderAddr = metadata.Pairs(routingFloorCapability, routingFloorCapabilityVersion)
		}
	}
	return &lobslawv1.PingResponse{}, nil
}

// A response with an unparseable floor is refused with turn.ErrInvalidFloor.
func TestRemoteRunnerRejectsBogusFloorInResponse(t *testing.T) {
	t.Parallel()

	client := &mockRPCClient{
		response: &lobslawv1.RunTurnResponse{
			Reply:               "ok",
			RoutingMinTrustTier: "totally-invalid-tier",
		},
	}
	remote := &RemoteRunner{client: client}

	_, err := remote.Run(context.Background(), turn.Request{
		Claims: &types.Claims{UserID: "alice"},
	})
	if err == nil {
		t.Fatal("RemoteRunner.Run accepted bogus floor; want error wrapping ErrInvalidFloor")
	}
	if !errors.Is(err, turn.ErrInvalidFloor) {
		t.Fatalf("error does not wrap ErrInvalidFloor: %v", err)
	}
}

func TestRemoteRunnerAcceptsValidFloor(t *testing.T) {
	t.Parallel()

	client := &mockRPCClient{
		response: &lobslawv1.RunTurnResponse{
			Reply:               "ok",
			RoutingMinTrustTier: "local",
		},
	}
	remote := &RemoteRunner{client: client}

	resp, err := remote.Run(context.Background(), turn.Request{
		Claims: &types.Claims{UserID: "alice"},
	})
	if err != nil {
		t.Fatalf("valid local floor rejected: %v", err)
	}
	if resp == nil {
		t.Fatal("nil response for valid floor")
	}
	if resp.RoutingFloor != types.TrustLocal {
		t.Fatalf("valid floor lost: got %v, want local", resp.RoutingFloor)
	}
}

// Resume refuses an unparseable floor the same way as Run.
func TestRemoteRunnerRejectsBogusFloorInResume(t *testing.T) {
	t.Parallel()

	client := &mockRPCClient{
		response: &lobslawv1.RunTurnResponse{
			Reply:               "ok",
			RoutingMinTrustTier: "bogus-tier",
		},
	}
	remote := &RemoteRunner{client: client}

	_, err := remote.Resume(context.Background(), turn.Request{
		Claims: &types.Claims{UserID: "alice"},
	}, nil)
	if err == nil {
		t.Fatal("RemoteRunner.Resume accepted bogus floor; want error wrapping ErrInvalidFloor")
	}
	if !errors.Is(err, turn.ErrInvalidFloor) {
		t.Fatalf("error does not wrap ErrInvalidFloor: %v", err)
	}
}
