package memory

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/dataformat"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestMemberReadySingleNode(t *testing.T) {
	t.Parallel()
	node := newSingleNodeRaft(t, true)
	waitTestRaftLeader(t, node)
	waitMemberReady(t, node, "ready", 0)
	if applied := node.fsm.lastApplied(); applied != 0 {
		t.Fatalf("idle leader durable watermark = %d, want 0", applied)
	}
}

func TestMemberReadyAbsent(t *testing.T) {
	t.Parallel()
	node := newSingleNodeRaft(t, false)
	if ready, status := node.MemberReady(); ready || status != "not-voter" {
		t.Fatalf("MemberReady = %v, %q; want false, not-voter", ready, status)
	}
}

func TestMemberReadyCluster(t *testing.T) {
	nodes := controlCluster(t)
	leader, follower := nodes[0], nodes[3]
	wireReadyProbes(nodes)
	if ready, status := follower.MemberReady(); ready || status != "not-voter" {
		t.Fatalf("absent member = %v, %q", ready, status)
	}
	if err := leader.Raft.AddNonvoter(follower.nodeID, follower.localAddr, 0, testRaftTimeout).Error(); err != nil {
		t.Fatal(err)
	}
	waitMemberReady(t, follower, "not-voter", leader.Raft.CommitIndex())
	if ready, status := follower.MemberReady(); ready || status != "not-voter" {
		t.Fatalf("non-voter = %v, %q", ready, status)
	}
	data, err := proto.Marshal(&pb.LogEntry{
		Op: pb.LogOp_LOG_OP_PUT, Id: "readiness-rule",
		Payload: &pb.LogEntry_PolicyRule{PolicyRule: &pb.PolicyRule{
			Id: "readiness-rule", Subject: "user:alice", Action: "memory:read", Resource: "*", Effect: "allow",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := leader.Apply(data, testRaftTimeout); err != nil {
		t.Fatal(err)
	}
	waitMemberReady(t, follower, "not-voter", leader.Raft.CommitIndex())
	if err := leader.AddVoter(follower.nodeID, follower.localAddr); err != nil {
		t.Fatal(err)
	}
	waitMemberReady(t, follower, "ready", leader.Raft.CommitIndex())
	// Disconnect both directions so no replacement leader can be elected.
	for _, node := range nodes {
		node.transport.(*raft.InmemTransport).DisconnectAll()
	}
	waitMemberReady(t, follower, "no-leader", 0)
}

func wireReadyProbes(nodes []*RaftNode) {
	for _, node := range nodes {
		node.SetUpgradeProbe(func(_ context.Context, member raft.Server) (*UpgradePeer, error) {
			for _, remote := range nodes {
				if remote.nodeID == member.ID {
					state, err := remote.fsm.store.ContractState()
					return &UpgradePeer{ID: string(remote.nodeID), Supported: dataformat.SupportedContracts(), State: state, AppliedIndex: remote.fsm.lastApplied()}, err
				}
			}
			return nil, errors.New("unknown member")
		})
	}
}

func readyWrite(t *testing.T, leader *RaftNode, id string) {
	t.Helper()
	data, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: id,
		Payload: &pb.LogEntry_PolicyRule{PolicyRule: &pb.PolicyRule{Id: id, Effect: "allow"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := leader.Apply(data, testRaftTimeout); err != nil {
		t.Fatal(err)
	}
}

func TestMemberReadyLaggingFollower(t *testing.T) {
	nodes := controlCluster(t)
	wireReadyProbes(nodes)
	leader, follower := nodes[0], nodes[1]
	waitMemberReady(t, follower, "ready", 0)
	leader.transport.(*raft.InmemTransport).Disconnect(follower.localAddr)
	for i := range 32 {
		readyWrite(t, leader, fmt.Sprintf("lag-%d", i))
	}
	if leader.Raft.CommitIndex() < follower.Raft.CommitIndex()+20 {
		t.Fatal("fixture did not leave the follower well behind")
	}
	if ready, status := follower.memberReady(); ready || status != "catching-up" {
		t.Fatalf("lagging follower = %v, %q", ready, status)
	}
	leader.transport.(*raft.InmemTransport).Connect(follower.localAddr, follower.transport)
	waitMemberReady(t, follower, "ready", leader.Raft.CommitIndex())
}

func TestMemberReadyHeldFSMAndLeaderBarrier(t *testing.T) {
	nodes := controlCluster(t)
	wireReadyProbes(nodes)
	leader, follower := nodes[0], nodes[1]
	// Hold Apply before it can update the durable watermark, while Raft still dispatches it.
	follower.fsm.mu.Lock()
	held := true
	defer func() {
		if held {
			follower.fsm.mu.Unlock()
		}
	}()
	readyWrite(t, leader, "held")
	deadline := time.Now().Add(testRaftTimeout)
	for follower.Raft.AppliedIndex() < leader.fsm.lastApplied() {
		if time.Now().After(deadline) {
			t.Fatal("Raft did not dispatch the held entry")
		}
		time.Sleep(testRaftPollInterval)
	}
	if follower.fsm.lastApplied() >= leader.fsm.lastApplied() {
		t.Fatal("fixture did not hold the durable watermark back")
	}
	if ready, status := follower.MemberReady(); ready || status != "catching-up" {
		t.Fatalf("held FSM = %v, %q", ready, status)
	}
	waitMemberReady(t, leader, "ready", 0)
	if err := leader.Raft.LeadershipTransferToServer(follower.nodeID, follower.localAddr).Error(); err != nil {
		t.Fatal(err)
	}
	// Transfer completes when the old leader steps down. Wait for the
	// target's election and leader announcement without issuing a barrier,
	// which cannot finish while this test holds the FSM.
	if err := follower.WaitForLeader(t.Context(), testRaftTimeout); err != nil {
		t.Fatalf("transfer did not elect the held follower: %v", err)
	}
	waitForKnownLeader(t, follower)
	if _, id := follower.Raft.LeaderWithID(); id != follower.nodeID || !follower.IsLeader() {
		t.Fatalf("expected held follower to lead, got %q", id)
	}
	if ready, status := follower.MemberReady(); ready || status != "catching-up" {
		t.Fatalf("leader before barrier = %v, %q", ready, status)
	}
	leader.publishLeadership()
	leader.memberReadiness.mu.Lock()
	barrierTerm := leader.memberReadiness.barrierTerm
	leader.memberReadiness.mu.Unlock()
	if barrierTerm != 0 {
		t.Fatal("leader barrier was not reset on leadership loss")
	}
	follower.fsm.mu.Unlock()
	held = false
	waitMemberReady(t, follower, "ready", 0)
	waitMemberReady(t, leader, "ready", 0)
}

func TestMemberReadyProbeAndCache(t *testing.T) {
	nodes := controlCluster(t)
	follower := nodes[1]
	waitForKnownLeader(t, follower)
	for _, tc := range []struct {
		name  string
		probe func(context.Context, raft.Server) (*UpgradePeer, error)
	}{
		{name: "missing"},
		{name: "error", probe: func(context.Context, raft.Server) (*UpgradePeer, error) { return nil, errors.New("offline") }},
		{name: "nil", probe: func(context.Context, raft.Server) (*UpgradePeer, error) { return nil, nil }},
		{name: "wrong ID", probe: func(context.Context, raft.Server) (*UpgradePeer, error) { return &UpgradePeer{ID: "other"}, nil }},
		{name: "timeout", probe: func(ctx context.Context, _ raft.Server) (*UpgradePeer, error) { <-ctx.Done(); return nil, ctx.Err() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			follower.SetUpgradeProbe(tc.probe)
			if ready, status := follower.memberReady(); ready || status != "catching-up" {
				t.Fatalf("MemberReady = %v, %q", ready, status)
			}
		})
	}
	calls, fail := 0, false
	follower.SetUpgradeProbe(func(_ context.Context, member raft.Server) (*UpgradePeer, error) {
		calls++
		if fail {
			return nil, errors.New("offline")
		}
		return &UpgradePeer{ID: string(member.ID)}, nil
	})
	if ready, status := follower.MemberReady(); !ready {
		t.Fatalf("initial check = %q", status)
	}
	fail = true
	for range 10 {
		if ready, _ := follower.MemberReady(); !ready {
			t.Fatal("cached result changed before expiry")
		}
	}
	if calls != 1 {
		t.Fatalf("probe calls = %d, want 1", calls)
	}
	time.Sleep(memberReadyTTL + testRaftPollInterval)
	if ready, _ := follower.MemberReady(); ready || calls != 2 {
		t.Fatalf("expired cache: ready=%v, calls=%d", ready, calls)
	}
	if ready, _ := follower.MemberReady(); ready || calls != 2 {
		t.Fatal("failed result was not cached")
	}
	fail = false
	if err := follower.fsm.store.Put(BucketRaftMeta, KeyLastAppliedIndex, []byte("invalid")); err != nil {
		t.Fatal(err)
	}
	follower.fsm.lastAppliedMu.Lock()
	follower.fsm.lastAppliedCached = false
	follower.fsm.lastAppliedMu.Unlock()
	if ready, status := follower.memberReady(); ready || status != "catching-up" {
		t.Fatalf("unreadable watermark = %v, %q", ready, status)
	}
}

func waitForKnownLeader(t *testing.T, node *RaftNode) {
	t.Helper()
	deadline := time.Now().Add(testRaftTimeout)
	for addr, _ := node.Raft.LeaderWithID(); addr == ""; addr, _ = node.Raft.LeaderWithID() {
		if time.Now().After(deadline) {
			t.Fatal("member has no known leader")
		}
		time.Sleep(testRaftPollInterval)
	}
}

func waitMemberReady(t *testing.T, node *RaftNode, want string, minimumCommit uint64) {
	t.Helper()
	deadline := time.NewTimer(testRaftTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(testRaftPollInterval)
	defer ticker.Stop()
	for {
		ready, status := node.MemberReady()
		if status == want && node.Raft.CommitIndex() >= minimumCommit {
			if ready != (want == "ready") {
				t.Fatalf("ready = %v for status %q", ready, status)
			}
			return
		}
		select {
		case <-deadline.C:
			t.Fatalf("MemberReady = %v, %q; want status=%q and commit >= %d", ready, status, want, minimumCommit)
		case <-ticker.C:
		}
	}
}
