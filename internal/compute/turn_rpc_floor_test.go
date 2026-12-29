package compute

import (
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// A peer must not downgrade a local-only turn by sending a tier name the router doesn't know.
func TestAuthenticatedRequestRejectsBadFloor(t *testing.T) {
	t.Parallel()

	// A bogus tier is rejected before the request proceeds.
	req := &lobslawv1.RunTurnRequest{
		Claims:              &lobslawv1.Claims{UserId: "alice"},
		RoutingMinTrustTier: "totally-bogus",
	}
	_, err := authenticatedRequest(req)
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("authenticatedRequest accepted bogus floor: got %v, want InvalidArgument", err)
	}
	// The fixed error message must not echo the invalid wire value back.
	if strings.Contains(err.Error(), "totally-bogus") {
		t.Fatalf("error leaked the invalid wire value: %v", err)
	}

	// A valid "local" floor survives the decode unchanged.
	goodReq := &lobslawv1.RunTurnRequest{
		Claims:              &lobslawv1.Claims{UserId: "bob"},
		RoutingMinTrustTier: "local",
	}
	decoded, err := authenticatedRequest(goodReq)
	if err != nil {
		t.Fatalf("valid local floor rejected: %v", err)
	}
	if decoded.RoutingFloor != types.TrustLocal {
		t.Fatalf("valid floor lost: got %v, want local", decoded.RoutingFloor)
	}
}
