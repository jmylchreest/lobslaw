package memory

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/discovery"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// TestForwardedReviewRejectionIsDefinite pins that a leader refusal other than a conflict is not reported as a retryable forwarding failure.
func TestForwardedReviewRejectionIsDefinite(t *testing.T) {
	voters := reviewVoters{{id: "a"}, {id: "b"}, {id: "c"}}
	for _, v := range voters {
		v.dir = t.TempDir()
		var err error
		if v.key, err = crypto.GenerateKey(); err != nil {
			t.Fatal(err)
		}
	}
	voters.start(t, true)
	t.Cleanup(func() {
		for _, v := range voters {
			v.stop()
		}
	})
	waitTestRaftLeader(t, voters[0].node)
	for _, v := range voters[1:] {
		if err := voters[0].node.AddVoter(raft.ServerID(v.id), raft.ServerAddress(v.id)); err != nil {
			t.Fatal(err)
		}
	}
	waitTestRaftLeader(t, voters[0].node)

	listen := map[string]string{}
	for _, v := range voters {
		lis, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		server := grpc.NewServer()
		pb.RegisterNodeServiceServer(server, discovery.NewService(discovery.NewRegistry(), types.NodeInfo{ID: types.NodeID(v.id), Address: v.id}, nil, nil, v.node))
		go func() { _ = server.Serve(lis) }()
		t.Cleanup(server.Stop)
		listen[v.id] = lis.Addr().String()
	}
	for _, v := range voters {
		v.node.SetLeaderDialer(func(_ context.Context, addr string) (*grpc.ClientConn, error) {
			return grpc.NewClient(listen[addr], grpc.WithTransportCredentials(insecure.NewCredentials()))
		})
		seedRetiredRecords(t, v.store, testReviewOwner, MaxReviewRetiredPerOwner)
		activateDirect(t, v.store, contractReviewRetirement)
	}
	leader := voters.leader(t)
	var follower *reviewVoter
	for _, v := range voters {
		if v != leader {
			follower = v
			break
		}
	}
	_, err := follower.reviews.SaveResponsibility(t.Context(), testResponsibility("fwd-1"))
	if !errors.Is(err, ErrReviewInvalid) || !errors.Is(err, ErrForwardRejected) || errors.Is(err, ErrForwardUnavailable) {
		t.Fatalf("forwarded rejection: %v", err)
	}
	if _, err := leader.reviews.SaveResponsibility(t.Context(), testResponsibility("fwd-2")); !errors.Is(err, ErrReviewInvalid) {
		t.Fatalf("local rejection: %v", err)
	}
	// A refusal at proposal time (contract 13 is not active) is as definite as one at apply.
	raw, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "01J0", Payload: &pb.LogEntry_BotInbox{BotInbox: &pb.BotInboxItem{Id: "01J0", Recipient: "flint", Sender: "operator", CorrelationId: ReviewInboxPlanPrefix + "{}"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := follower.node.ApplyOrForward(t.Context(), raw, time.Second); !errors.Is(err, ErrForwardRejected) || errors.Is(err, ErrForwardUnavailable) {
		t.Fatalf("forwarded proposal refusal looks retryable: %v", err)
	}
}

func TestProposalRefusalIsDefiniteAndKeepsItsText(t *testing.T) {
	err := proposalRefusedError{errors.New("review inbox requires active data contract 13")}
	if !errors.Is(err, ErrProposalRefused) || status.Code(err) != codes.InvalidArgument || err.Error() != "review inbox requires active data contract 13" {
		t.Fatalf("refusal not definite: %v code %v", err, status.Code(err))
	}
	wrapped := fmt.Errorf("apply: %w", err)
	if !errors.Is(wrapped, ErrProposalRefused) || status.Code(wrapped) != codes.InvalidArgument {
		t.Fatalf("wrapping lost the refusal: %v", wrapped)
	}
}
