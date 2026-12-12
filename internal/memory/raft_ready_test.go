package memory

import (
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/protobuf/proto"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestMemberReadySingleNode(t *testing.T) {
	t.Parallel()
	node := newSingleNodeRaft(t, true)
	waitTestRaftLeader(t, node)
	waitMemberReady(t, node, "ready", 0)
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
