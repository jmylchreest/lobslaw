package node

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/discovery"
	"github.com/jmylchreest/lobslaw/internal/lifecycle"
	"github.com/jmylchreest/lobslaw/internal/memory"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestShutdownHandsOffLeadership(t *testing.T) {
	for _, mode := range []string{"healthy", "no qualifying target", "prepared upgrade"} {
		t.Run(mode, func(t *testing.T) {
			nodes := shutdownCluster(t)
			leader := nodes[0]
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var probes atomic.Int32
			leader.raft.SetUpgradeProbe(func(_ context.Context, member raft.Server) (*memory.UpgradePeer, error) {
				probes.Add(1)
				if mode == "no qualifying target" {
					return nil, errors.New("member unavailable")
				}
				return shutdownPeer(nodes[1:], member.ID)
			})
			if mode == "prepared upgrade" {
				if _, err := leader.raft.ChangeUpgrade(ctx, &pb.ChangeUpgradeRequest{Action: "prepare", TransitionId: "shutdown", Target: 2}); err != nil {
					t.Fatal(err)
				}
			}
			status, err := leader.raft.UpgradeStatus()
			if err != nil {
				t.Fatal(err)
			}
			waitForRoutineReplication(t, func() bool {
				for _, n := range nodes[1:] {
					peer, err := n.raft.UpgradeStatus()
					if err != nil || peer.AppliedIndex < status.AppliedIndex {
						return false
					}
				}
				return true
			})
			prepared, err := leader.store.ContractState()
			if err != nil {
				t.Fatal(err)
			}

			// Hold the background drain so assertions run before Shutdown stops Raft or returns.
			draining, release := make(chan struct{}), make(chan struct{})
			leader.background.Go(ctx, func(ctx context.Context) {
				<-ctx.Done()
				close(draining)
				<-release
			})
			done := make(chan struct{})
			var shutdownErr error
			go func() {
				shutdownErr = leader.Shutdown(ctx)
				close(done)
			}()
			defer func() {
				close(release)
				select {
				case <-done:
				case <-time.After(10 * time.Second):
					t.Error("Shutdown did not finish after releasing the drain")
				}
			}()
			select {
			case <-draining:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			select {
			case <-done:
				t.Fatalf("Shutdown returned before drain: %v", shutdownErr)
			default:
			}
			if mode == "no qualifying target" {
				if probes.Load() != 2 || !leader.raft.IsLeader() {
					t.Fatalf("no-target shutdown: probes = %d, departing node leader = %v", probes.Load(), leader.raft.IsLeader())
				}
			} else {
				if leader.raft.IsLeader() {
					t.Fatal("departing node still leads at the shutdown drain")
				}
				// The transfer future can finish when the old leader steps
				// down, before the target processes its winning vote. Keep
				// the drain blocked until the target takes leadership.
				waitForRoutineReplication(t, nodes[1].raft.IsLeader)
			}
			// Release the drain and require the complete shutdown to finish.
			release <- struct{}{}
			select {
			case <-done:
				if shutdownErr != nil {
					t.Fatal(shutdownErr)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if mode != "no qualifying target" {
				assertForwardedShutdownWrite(ctx, t, nodes[2])
				if mode == "prepared upgrade" {
					state, err := nodes[1].store.ContractState()
					if err != nil || state.Prepared == nil || !reflect.DeepEqual(state, prepared) {
						t.Fatalf("hand-off changed the prepared transition: %+v, %v", state, err)
					}
					if err := nodes[1].raft.AddVoter("extra", "extra"); err == nil {
						t.Fatal("hand-off lifted the prepared membership freeze")
					}
				}
			}
		})
	}
}

func shutdownPeer(nodes []*Node, id raft.ServerID) (*memory.UpgradePeer, error) {
	for _, n := range nodes {
		status, err := n.raft.UpgradeStatus()
		if err != nil {
			return nil, err
		}
		if status.NodeId == string(id) {
			state, err := n.store.ContractState()
			return &memory.UpgradePeer{ID: status.NodeId, State: state, Supported: status.SupportedContracts, AppliedIndex: status.AppliedIndex}, err
		}
	}
	return nil, errors.New("unknown member")
}

func assertForwardedShutdownWrite(ctx context.Context, t *testing.T, follower *Node) {
	t.Helper()
	waitForRoutineReplication(t, func() bool { return follower.raft.LeaderAddress() == "shutdown-b" })
	if follower.raft.IsLeader() {
		t.Fatal("write must originate on a surviving follower")
	}
	raw, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "after-shutdown", Payload: &pb.LogEntry_PolicyRule{PolicyRule: &pb.PolicyRule{Id: "after-shutdown", Subject: "user:test", Action: "memory:read", Resource: "*", Effect: "allow"}}})
	if err != nil {
		t.Fatal(err)
	}
	if result, err := follower.raft.ApplyOrForward(ctx, raw, 5*time.Second); err != nil || result != nil {
		t.Fatalf("forwarded write after hand-off: %v, %v", result, err)
	}
	waitForRoutineReplication(t, func() bool {
		_, err := follower.store.Get(memory.BucketPolicyRules, "after-shutdown")
		return err == nil
	})
}

func TestGenerationJobWriteForwardsFromFollower(t *testing.T) {
	nodes := shutdownCluster(t)
	leader, follower := nodes[0], nodes[1]
	waitForRoutineReplication(t, func() bool { return string(follower.raft.LeaderAddress()) == "shutdown-a" })
	if follower.raft.IsLeader() || !leader.raft.IsLeader() {
		t.Fatal("expected the generation job to originate on a follower")
	}
	handle := compute.JobHandle{Driver: "test-driver", Raw: "job-1"}
	id, err := follower.startGenerationJob(t.Context(), handle, "test-provider", "test video")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := leader.store.Get(memory.BucketCommitments, id)
	if err != nil {
		t.Fatal(err)
	}
	var job pb.AgentCommitment
	if err := proto.Unmarshal(raw, &job); err != nil {
		t.Fatal(err)
	}
	got, err := compute.DecodeJobHandle(job.Params[paramJobHandle])
	if err != nil || got != handle || job.HandlerRef != GenerationPollHandlerRef {
		t.Fatalf("leader stored generation job %v, decoded handle %v, error %v", &job, got, err)
	}
}

// Reuse the node forwarding fixture with three voters and the real shutdown lifecycle.
func shutdownCluster(t *testing.T) []*Node {
	t.Helper()
	var nodes []*Node
	var transports []*raft.InmemTransport
	listeners := make(map[string]*bufconn.Listener)
	for _, id := range []string{"shutdown-a", "shutdown-b", "shutdown-c"} {
		n, transport := routineRaftNode(t, id, len(nodes) == 0)
		n.log = slog.Default()
		n.server = grpc.NewServer()
		n.shutdownOnce = make(chan struct{})
		n.background = lifecycle.NewGroup(n.log)
		listener := bufconn.Listen(1 << 20)
		listeners[id] = listener
		pb.RegisterNodeServiceServer(n.server, discovery.NewService(discovery.NewRegistry(), types.NodeInfo{ID: types.NodeID(id)}, nil, nil, n.raft))
		go func() { _ = n.server.Serve(listener) }()
		t.Cleanup(n.server.Stop)
		t.Cleanup(func() { _ = listener.Close() })
		n.raft.SetLeaderDialer(func(_ context.Context, addr string) (*grpc.ClientConn, error) {
			return grpc.NewClient("passthrough:///"+addr, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listeners[addr].DialContext(ctx) }))
		})
		nodes = append(nodes, n)
		transports = append(transports, transport)
		t.Cleanup(func() { _ = transport.Close() })
	}
	for i, transport := range transports {
		for j, peer := range transports {
			if i != j {
				transport.Connect(peer.LocalAddr(), peer)
			}
		}
	}
	if err := nodes[0].raft.WaitForLeader(t.Context(), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	for _, transport := range transports[1:] {
		if err := nodes[0].raft.AddVoter(raft.ServerID(transport.LocalAddr()), transport.LocalAddr()); err != nil {
			t.Fatal(err)
		}
	}
	return nodes
}
