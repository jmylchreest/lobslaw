package memory_test

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/grpc"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/pkg/rafttransport"
)

func TestSessionSupersedeTwoNodesReadSameTranscript(t *testing.T) {
	if testing.Short() {
		t.Skip("socket integration test")
	}
	certDir, caCert, caKey, caCertPath := newClusterCA(t)

	const nodeCount = 2
	nodes := make([]*clusterNode, nodeCount)
	for i := range nodeCount {
		nodes[i] = newClusterNode(t, i, certDir, caCertPath, caCert, caKey)
		t.Cleanup(nodes[i].shutdown)
	}

	for i, n := range nodes {
		rt, err := rafttransport.New(rafttransport.Config{
			LocalAddr: raft.ServerAddress(n.addr),
			DialOpts:  []grpc.DialOption{grpc.WithTransportCredentials(clientCredsFor(t, certDir, i))},
		})
		if err != nil {
			t.Fatalf("rafttransport.New for %s: %v", n.id, err)
		}
		rt.Register(n.server)
		n.transport = rt
	}

	for _, n := range nodes {
		go func(server *grpc.Server, ln net.Listener) {
			// Shutdown closes the listener, so its expected stop error needs no recovery.
			_ = server.Serve(ln)
		}(n.server, n.listener)
	}

	for _, n := range nodes {
		r, err := memory.NewRaft(memory.RaftConfig{
			NodeID:    n.id,
			LocalAddr: raft.ServerAddress(n.addr),
			DataDir:   filepath.Join(t.TempDir(), n.id),
			Bootstrap: false,
			Transport: n.transport.RaftTransport(),
		}, n.fsm)
		if err != nil {
			t.Fatalf("NewRaft %s: %v", n.id, err)
		}
		n.raft = r
	}

	leader := nodes[0]
	bootstrapFuture := leader.raft.Raft.BootstrapCluster(raft.Configuration{
		Servers: []raft.Server{{
			ID:       raft.ServerID(leader.id),
			Address:  raft.ServerAddress(leader.addr),
			Suffrage: raft.Voter,
		}},
	})
	if err := bootstrapFuture.Error(); err != nil && !errors.Is(err, raft.ErrCantBootstrap) {
		t.Fatalf("bootstrap: %v", err)
	}
	if err := leader.raft.WaitForLeader(t.Context(), 5*time.Second); err != nil {
		t.Fatalf("leader election: %v", err)
	}

	for i := 1; i < nodeCount; i++ {
		if err := leader.raft.AddVoter(raft.ServerID(nodes[i].id), raft.ServerAddress(nodes[i].addr)); err != nil {
			t.Fatalf("AddVoter %s: %v", nodes[i].id, err)
		}
	}

	ctx := context.Background()
	ref := memory.SessionRef{Channel: "telegram", ChannelID: "42", UserID: "alice"}
	svc := memory.NewSessionService(leader.raft, leader.store, memory.SessionConfig{})
	if _, err := svc.Append(ctx, ref, "tg-7", []memory.TranscriptMessage{{Role: "user", Content: "original"}, {Role: "assistant", Content: "old answer"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Supersede(ctx, ref, "tg-7", []memory.TranscriptMessage{{Role: "user", Content: "corrected"}, {Role: "assistant", Content: "new answer"}}); err != nil {
		t.Fatal(err)
	}
	want := []memory.TranscriptMessage{
		{Seq: 3, TurnID: "tg-7", Role: "user", Content: "corrected"},
		{Seq: 4, TurnID: "tg-7", Role: "assistant", Content: "new answer"},
	}
	for _, node := range nodes {
		reader := memory.NewSessionService(node.raft, node.store, memory.SessionConfig{})
		deadline := time.Now().Add(5 * time.Second)
		for {
			got, err := reader.Load(ctx, ref)
			if err != nil {
				t.Fatal(err)
			}
			if reflect.DeepEqual(got, want) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s transcript = %+v, want %+v", node.id, got, want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	if _, err := memory.NewSessionService(nodes[1].raft, nodes[1].store, memory.SessionConfig{}).Supersede(ctx, ref, "tg-7", []memory.TranscriptMessage{{Role: "user", Content: "stale follower"}}); err == nil {
		t.Fatal("follower computed replacement keys")
	}
}
