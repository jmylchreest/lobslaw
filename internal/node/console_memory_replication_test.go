package node

import (
	"context"
	"errors"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/hashicorp/raft"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/internal/discovery"
	"github.com/jmylchreest/lobslaw/internal/memory"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestConsoleMemoryChangeWaitsForReplication(t *testing.T) {
	for _, test := range []struct {
		name        string
		replacement *string
		cancel      bool
		closeStore  bool
		unavailable bool
		contextErr  error
	}{
		{name: "edit", replacement: new("My favourite colour is dark teal")},
		{name: "delete"},
		{name: "cancel after commit", replacement: new("My favourite colour is dark teal"), cancel: true, unavailable: true, contextErr: context.Canceled},
		{name: "store fails after commit", closeStore: true, unavailable: true},
		{name: "catch-up times out after commit", replacement: new("My favourite colour is dark teal"), unavailable: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			replacement := test.replacement
			replica := newMemoryReplicaFixture(t)
			follower, leaderTransport, followerTransport := replica.follower, replica.leaderTransport, replica.followerTransport
			id, acknowledged, reply := replica.id, replica.acknowledged, replica.reply

			// Pause only replication; the real leader still commits each forwarded proposal.
			if replacement == nil {
				leaderTransport.DisconnectAll()
				followerTransport.DisconnectAll()
			}
			svc := console.New(console.Config{Bots: follower.botSvc, Memory: follower.newMemoryLister()})
			claims := &types.Claims{UserID: "alice"}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- svc.ChangeMemory(ctx, claims, "fern", id, replacement) }()
			writes := 2
			if replacement != nil {
				writes++
			}
			for i := range writes {
				select {
				case <-acknowledged:
				case <-ctx.Done():
					t.Fatal("proposals did not commit")
				}
				if i == 0 && replacement != nil {
					waitForRoutineReplication(t, func() bool {
						rows, total, err := svc.Memory(ctx, claims, "fern")
						return err == nil && total == 2 && len(rows) == 2
					})
					leaderTransport.DisconnectAll()
					followerTransport.DisconnectAll()
				}
				select {
				case reply <- struct{}{}:
				case <-ctx.Done():
					t.Fatal("proposal response was not released")
				}
			}
			select {
			case err := <-done:
				rows, _, listErr := svc.Memory(ctx, claims, "fern")
				t.Fatalf("change returned before its local list caught up: change=%v list=%+v err=%v", err, rows, listErr)
			case <-time.After(100 * time.Millisecond):
			}
			if test.cancel {
				cancel()
			}
			if test.closeStore {
				if err := follower.store.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if test.unavailable {
				if err := <-done; !errors.Is(err, console.ErrUnavailable) || err.Error() != console.ErrUnavailable.Error() {
					t.Fatalf("failed catch-up must return a fixed service error: %v", err)
				}
				if !errors.Is(ctx.Err(), test.contextErr) {
					t.Fatalf("catch-up outlived its own deadline: caller error = %v", ctx.Err())
				}
				return
			}
			leaderTransport.Connect(followerTransport.LocalAddr(), followerTransport)
			followerTransport.Connect(leaderTransport.LocalAddr(), leaderTransport)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			rows, total, err := svc.Memory(ctx, claims, "fern")
			if err != nil {
				t.Fatal(err)
			}
			texts := make([]string, len(rows))
			for i, row := range rows {
				texts[i] = row.Text
			}
			var want []string
			if replacement != nil {
				want = []string{*replacement}
			}
			if total != len(want) || !slices.Equal(texts, want) {
				t.Fatalf("list did not show just the saved wording: %+v", rows)
			}
		})
	}
}

type memoryReplicaFixture struct {
	follower                           *Node
	leaderTransport, followerTransport *raft.InmemTransport
	acknowledged, reply                chan struct{}
	id                                 string
}

func newMemoryReplicaFixture(t *testing.T) *memoryReplicaFixture {
	t.Helper()
	leader, leaderTransport := routineRaftNode(t, "memory-leader", true)
	follower, followerTransport := routineRaftNode(t, "memory-follower", false)
	leaderTransport.Connect(followerTransport.LocalAddr(), followerTransport)
	followerTransport.Connect(leaderTransport.LocalAddr(), leaderTransport)
	if err := leader.raft.WaitForLeader(t.Context(), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	activateTeamFixture(t, leader.store)
	activateTeamFixture(t, follower.store)
	leader.botSvc = memory.NewBotService(leader.raft, leader.store)
	follower.botSvc = memory.NewBotService(follower.raft, follower.store)
	if _, err := leader.botSvc.Put(t.Context(), &pb.BotRecord{Id: "fern", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	id, err := memory.Remember(t.Context(), leader.raft, nil, 0, &pb.EpisodicRecord{Owner: "bot:fern", Event: "My favourite colour is teal", Retention: pb.Retention_RETENTION_LONG_TERM})
	if err != nil {
		t.Fatal(err)
	}
	if err := leader.raft.Raft.AddNonvoter("memory-follower", followerTransport.LocalAddr(), 0, 5*time.Second).Error(); err != nil {
		t.Fatal(err)
	}
	waitForRoutineReplication(t, func() bool {
		_, err := follower.store.Get(memory.BucketEpisodicRecords, id)
		return err == nil && follower.raft.LeaderAddress() == leaderTransport.LocalAddr()
	})

	acknowledged := make(chan struct{})
	reply := make(chan struct{})
	server := grpc.NewServer(grpc.UnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		out, err := handler(ctx, req)
		if err == nil {
			select {
			case acknowledged <- struct{}{}:
			case <-ctx.Done():
			}
			select {
			case <-reply:
			case <-ctx.Done():
			}
		}
		return out, err
	}))
	listener := bufconn.Listen(1 << 20)
	pb.RegisterNodeServiceServer(server, discovery.NewService(discovery.NewRegistry(), types.NodeInfo{ID: "memory-leader"}, nil, nil, leader.raft))
	go func() {
		if err := server.Serve(listener); err != nil {
			t.Errorf("serve: %v", err)
		}
	}()
	t.Cleanup(server.Stop)
	follower.raft.SetLeaderDialer(func(_ context.Context, addr string) (*grpc.ClientConn, error) {
		if addr != string(leaderTransport.LocalAddr()) {
			return nil, errors.New("unexpected leader address")
		}
		return grpc.NewClient("passthrough:///memory-leader", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
	})
	return &memoryReplicaFixture{follower: follower, leaderTransport: leaderTransport, followerTransport: followerTransport, acknowledged: acknowledged, reply: reply, id: id}
}
