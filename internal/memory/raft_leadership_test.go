package memory

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/dataformat"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestHandOffLeadershipTransfersToCaughtUpVoter(t *testing.T) {
	for _, mode := range []string{"first voter", "first voter unavailable", "checked transfer rejects first voter", "first probe times out", "second probe times out"} {
		t.Run(mode, func(t *testing.T) {
			nodes := controlCluster(t)
			leader := nodes[0]
			applyHandOffTestRule(t, leader, "before-hand-off")
			ctx, cancel := context.WithTimeout(t.Context(), testRaftTimeout)
			defer cancel()
			ticker := time.NewTicker(testRaftPollInterval)
			defer ticker.Stop()
			for _, node := range nodes[1:3] {
				for node.fsm.lastApplied() < leader.fsm.lastApplied() {
					select {
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					case <-ticker.C:
					}
				}
			}
			var probed []raft.ServerID
			leader.SetUpgradeProbe(func(ctx context.Context, member raft.Server) (*UpgradePeer, error) {
				probed = append(probed, member.ID)
				if member.ID == "b" && (mode == "first probe times out" || mode == "second probe times out" && len(probed) == 2) {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				if member.ID == "b" && (mode == "first voter unavailable" || mode == "checked transfer rejects first voter" && len(probed) == 2) {
					return nil, errors.New("unavailable")
				}
				for _, node := range nodes {
					if node.nodeID == member.ID {
						state, err := node.fsm.store.ContractState()
						return &UpgradePeer{ID: string(member.ID), State: state, Supported: dataformat.SupportedContracts(), AppliedIndex: node.fsm.lastApplied()}, err
					}
				}
				return nil, errors.New("unknown member")
			})
			target := nodes[1]
			if mode != "first voter" {
				target = nodes[2]
			}
			handOffCtx, cancelHandOff := context.WithTimeout(ctx, 2*time.Second)
			defer cancelHandOff()
			id, err := leader.HandOffLeadership(handOffCtx)
			if err != nil || id != target.nodeID {
				t.Fatalf("HandOffLeadership = %q, %v; want %q, nil", id, err, target.nodeID)
			}
			if err := handOffCtx.Err(); err != nil {
				t.Fatalf("hand-off exceeded the overall budget: %v", err)
			}
			if len(probed) == 0 || probed[0] != "b" {
				t.Fatalf("voters not tried in stable order: %v", probed)
			}
			waitTestRaftLeader(t, target)
			if leader.IsLeader() {
				t.Fatal("original node remains leader")
			}
			applyHandOffTestRule(t, target, "after-hand-off")
		})
	}
}

func TestHandOffLeadershipNoOp(t *testing.T) {
	t.Run("follower", func(t *testing.T) {
		nodes := controlCluster(t)
		id, err := nodes[1].HandOffLeadership(t.Context())
		if err != nil || id != "" || !nodes[0].IsLeader() {
			t.Fatalf("follower hand-off = %q, %v; original leader = %v", id, err, nodes[0].IsLeader())
		}
	})
	t.Run("single voter", func(t *testing.T) {
		node := newSingleNodeRaft(t, true)
		waitTestRaftLeader(t, node)
		index := node.Raft.LastIndex()
		id, err := node.HandOffLeadership(t.Context())
		if err != nil || id != "" || !node.IsLeader() || node.Raft.LastIndex() != index {
			t.Fatalf("single voter hand-off = %q, %v; leader = %v", id, err, node.IsLeader())
		}
	})
}

func TestHandOffLeadershipNoQualifyingVoter(t *testing.T) {
	nodes := controlCluster(t)
	leader := nodes[0]
	applyHandOffTestRule(t, leader, "catch-up-watermark")
	for _, mode := range []string{"no probe", "probe failure", "behind", "identity", "contract", "epoch", "unsupported"} {
		t.Run(mode, func(t *testing.T) {
			var probed []raft.ServerID
			leader.SetUpgradeProbe(func(_ context.Context, member raft.Server) (*UpgradePeer, error) {
				probed = append(probed, member.ID)
				state, err := leader.fsm.store.ContractState()
				peer := &UpgradePeer{ID: string(member.ID), State: state, Supported: dataformat.SupportedContracts(), AppliedIndex: leader.fsm.lastApplied()}
				switch mode {
				case "probe failure":
					return nil, errors.New("offline")
				case "behind":
					peer.AppliedIndex--
				case "identity":
					peer.ID = "unknown"
				case "contract":
					peer.State.Active++
				case "epoch":
					peer.State.Epoch++
				case "unsupported":
					peer.Supported = nil
				}
				return peer, err
			})
			if mode == "no probe" {
				leader.SetUpgradeProbe(nil)
			}
			id, err := leader.HandOffLeadership(t.Context())
			if id != "" || err == nil || !strings.Contains(err.Error(), "leadership hand-off") || !leader.IsLeader() {
				t.Fatalf("HandOffLeadership = %q, %v; original leader = %v", id, err, leader.IsLeader())
			}
			if mode != "no probe" && !slices.Equal(probed, []raft.ServerID{"b", "c"}) {
				t.Fatalf("probed %v; want [b c]", probed)
			}
		})
	}
}

func TestHandOffLeadershipHonoursTimeout(t *testing.T) {
	nodes := controlCluster(t)
	leader := nodes[0]
	leader.SetUpgradeProbe(func(ctx context.Context, _ raft.Server) (*UpgradePeer, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	id, err := leader.HandOffLeadership(ctx)
	if id != "" || !errors.Is(err, context.DeadlineExceeded) || !leader.IsLeader() {
		t.Fatalf("HandOffLeadership = %q, %v; original leader = %v", id, err, leader.IsLeader())
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("hand-off ignored timeout: %v", elapsed)
	}
}

func applyHandOffTestRule(t *testing.T, node *RaftNode, id string) {
	t.Helper()
	raw, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: id, Payload: &pb.LogEntry_PolicyRule{PolicyRule: &pb.PolicyRule{Id: id, Subject: "user:test", Action: "memory:read", Resource: "*", Effect: "allow"}}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := node.Apply(raw, testRaftTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if err, ok := result.(error); ok {
		t.Fatal(err)
	}
	if _, err := node.fsm.store.Get(BucketPolicyRules, id); err != nil {
		t.Fatal(err)
	}
}

// TestSetLeadershipCallbackSeedsCurrentState verifies that wiring the
// callback after the node already became leader still surfaces the
// current state — the bug was that a leadership transition that
// happened before SetLeadershipCallback was called would be lost.
func TestSetLeadershipCallbackSeedsCurrentState(t *testing.T) {
	t.Parallel()
	node := newSingleNodeRaft(t, true)
	if err := node.WaitForLeader(t.Context(), 5*time.Second); err != nil {
		t.Fatal(err)
	}

	var fired atomic.Int32
	var lastSeen atomic.Bool
	node.SetLeadershipCallback(func(isLeader bool) {
		fired.Add(1)
		lastSeen.Store(isLeader)
	})

	if got := fired.Load(); got < 1 {
		t.Errorf("callback did not seed on registration; fired=%d", got)
	}
	if !lastSeen.Load() {
		t.Error("seeded value = false; expected true since node is the leader")
	}
}

// TestPublishLeadershipReconciles checks that publishLeadership reads
// state fresh and forwards the live value, regardless of any prior
// callback emissions. The reconciliation tick relies on this being
// correct.
func TestPublishLeadershipReconciles(t *testing.T) {
	t.Parallel()
	node := newSingleNodeRaft(t, true)
	if err := node.WaitForLeader(t.Context(), 5*time.Second); err != nil {
		t.Fatal(err)
	}

	var seen atomic.Bool
	node.SetLeadershipCallback(func(isLeader bool) { seen.Store(isLeader) })

	seen.Store(false) // pretend a stale value
	node.publishLeadership()
	if !seen.Load() {
		t.Error("publishLeadership did not refresh callback to live state")
	}
}

func TestNewRaftDefaultTimeouts(t *testing.T) {
	t.Parallel()
	node := newSingleNodeRaft(t, false)
	cfg := node.Raft.ReloadableConfig()
	if cfg.HeartbeatTimeout != time.Second || cfg.ElectionTimeout != 2*time.Second {
		t.Fatalf("heartbeat = %v, election = %v; want 1s and 2s", cfg.HeartbeatTimeout, cfg.ElectionTimeout)
	}
	// Raft validates lease <= heartbeat <= election at construction.
	// ReloadConfig keeps the live lease and revalidates it against the new heartbeat.
	cfg.HeartbeatTimeout = 500 * time.Millisecond
	if err := node.Raft.ReloadConfig(cfg); err == nil || !strings.Contains(err.Error(), "LeaderLeaseTimeout") {
		t.Fatalf("Raft must reject a 500ms heartbeat because the effective leader lease is longer, got %v", err)
	}
}

func TestWaitForLeaderReturnsOnceLeader(t *testing.T) {
	t.Parallel()
	if err := newSingleNodeRaft(t, true).WaitForLeader(t.Context(), time.Hour); err != nil {
		t.Fatal(err)
	}
}

// A node that will never lead must still let its caller go when the caller gives up.
func TestWaitForLeaderHonoursCancellation(t *testing.T) {
	t.Parallel()
	follower := newSingleNodeRaft(t, false)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- follower.WaitForLeader(ctx, time.Hour) }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("WaitForLeader ignored a cancelled context")
	}
}

func newSingleNodeRaft(t *testing.T, bootstrap bool) *RaftNode {
	t.Helper()
	dataDir := t.TempDir()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(filepath.Join(dataDir, "state.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	fsm := NewFSM(store)

	_, inmem := raft.NewInmemTransport(raft.ServerAddress("solo"))
	node, err := NewRaft(RaftConfig{
		NodeID:    "solo",
		LocalAddr: "solo",
		DataDir:   dataDir,
		Bootstrap: bootstrap,
		Transport: inmem,
	}, fsm)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = node.Shutdown()
		_ = store.Close()
	})
	return node
}
