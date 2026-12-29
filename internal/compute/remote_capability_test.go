package compute

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type legacyFloorServer struct {
	*TurnServer
	failed bool
	pings  *atomic.Int64
}

func (s legacyFloorServer) Ping(context.Context, *pb.PingRequest) (*pb.PingResponse, error) {
	if s.pings != nil {
		s.pings.Add(1)
	}
	if s.failed {
		return nil, status.Error(codes.Unavailable, "sensitive backend address")
	}
	return &pb.PingResponse{}, nil
}

func TestRemoteUnflooredTurnsSkipCapabilityProbe(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"Run", "Resume"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rec := &recordingRunner{}
			var pings atomic.Int64
			remote := &RemoteRunner{client: startTurnServiceRPC(t, legacyFloorServer{TurnServer: NewTurnServer(rec), pings: &pings})}
			req := turn.Request{Message: "ordinary content", Claims: &types.Claims{UserID: "alice"}}
			var resp *turn.Response
			var err error
			wantReply := "hello alice"
			if name == "Resume" {
				resp, err = remote.Resume(t.Context(), req, []turn.Message{{Role: "user", Content: "ordinary history"}})
				wantReply = "resumed alice"
			} else {
				resp, err = remote.Run(t.Context(), req)
			}
			if got := pings.Load(); got != 0 {
				t.Errorf("Ping calls = %d, want 0", got)
			}
			if err != nil {
				t.Fatal(err)
			}
			if resp == nil || resp.Reply != wantReply || rec.last.Message != req.Message {
				t.Fatalf("response=%+v sent=%q, want reply=%q sent=%q", resp, rec.last.Message, wantReply, req.Message)
			}
		})
	}
}

func TestRemoteRoutingFloorCapabilityBeforeContent(t *testing.T) {
	t.Parallel()
	for _, failed := range []bool{false, true} {
		for _, resume := range []bool{false, true} {
			rec := &recordingRunner{}
			remote := &RemoteRunner{client: startTurnServiceRPC(t, legacyFloorServer{TurnServer: NewTurnServer(rec), failed: failed})}
			req := turn.Request{Message: "private content", RoutingFloor: types.TrustLocal, Claims: &types.Claims{UserID: "alice"}}
			ctx := turn.WithTurnApproval(t.Context(), "tool:exec", "read_file")
			var err error
			if resume {
				_, err = remote.Resume(ctx, req, []turn.Message{{Role: "user", Content: "private history"}})
			} else {
				_, err = remote.Run(ctx, req)
			}
			if !errors.Is(err, ErrRoutingFloorUnsupported) || err.Error() != "compute backend does not support routing floors; upgrade the compute node" || rec.last.Message != "" || !turn.ApprovalPending(ctx) {
				t.Fatalf("failed=%v resume=%v: sent=%q err=%v", failed, resume, rec.last.Message, err)
			}
		}
	}
}
