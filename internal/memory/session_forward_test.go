package memory

import (
	"context"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/jmylchreest/lobslaw/internal/discovery"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestSessionForwardedAppendWaitsForFollower(t *testing.T) {
	nodes := controlCluster(t)
	leader, follower := nodes[0], nodes[3]
	for _, n := range nodes {
		activateDirect(t, n.fsm.store, contractSessionCAS)
	}
	if err := leader.Raft.AddNonvoter(follower.nodeID, follower.localAddr, 0, testRaftTimeout).Error(); err != nil {
		t.Fatal(err)
	}
	ref := SessionRef{Channel: "rest", ChannelID: "forwarded"}
	leaderSessions := NewSessionService(leader, leader.fsm.store, SessionConfig{})
	followerSessions := NewSessionService(follower, follower.fsm.store, SessionConfig{})
	ctx, cancel := context.WithTimeout(t.Context(), testRaftTimeout)
	defer cancel()
	if _, err := leaderSessions.Append(ctx, ref, "initial", []TranscriptMessage{userMsg("earlier question")}); err != nil {
		t.Fatal(err)
	}
	wantIndex := leader.fsm.lastApplied()
	for follower.fsm.lastApplied() < wantIndex {
		select {
		case <-ctx.Done():
			t.Fatal("follower did not apply the initial session")
		case <-time.After(testRaftPollInterval):
		}
	}

	// Pause the follower's FSM without interrupting Raft transport or local reads.
	blocked, err := follower.fsm.store.loadDB().Begin(true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blocked.Rollback() }()
	if _, err := leaderSessions.Append(ctx, ref, "winner", []TranscriptMessage{assistantMsg("leader's answer")}); err != nil {
		t.Fatal(err)
	}
	aborted := make(chan struct{}, 1)
	server := grpc.NewServer(grpc.UnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		resp, err := handler(ctx, req)
		if _, ok := req.(*pb.ProposeRequest); ok && status.Code(err) == codes.Aborted {
			aborted <- struct{}{}
		}
		return resp, err
	}))
	pb.RegisterNodeServiceServer(server, discovery.NewService(discovery.NewRegistry(), types.NodeInfo{}, nil, nil, leader))
	listener := bufconn.Listen(1 << 20)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	follower.SetLeaderDialer(func(context.Context, string) (*grpc.ClientConn, error) {
		return grpc.NewClient("passthrough:///leader", grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
	})

	result := make(chan error, 1)
	go func() {
		_, err := followerSessions.Append(ctx, ref, "follower", []TranscriptMessage{assistantMsg("follower's answer")})
		result <- err
	}()
	select {
	case <-aborted:
	case err := <-result:
		t.Fatalf("expected a forwarded CAS rejection while the follower was stale: %v", err)
	case <-ctx.Done():
		t.Fatal("no forwarded proposal reached the leader")
	}
	select {
	case err := <-result:
		t.Fatalf("append gave up before the follower could catch up: %v", err)
	case <-time.After(3 * sessionCatchUpPoll):
	}
	if err := blocked.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatalf("append was lost after follower caught up: %v", err)
	}
	got, err := leaderSessions.Load(ctx, ref)
	if err != nil || len(got) != 3 || got[1].TurnID != "winner" || got[2].TurnID != "follower" {
		t.Fatalf("durable transcript lost a turn: %+v, %v", got, err)
	}
}
