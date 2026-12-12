package memory

import (
	"testing"

	"github.com/hashicorp/raft"
)

func TestCommittedSelfAddress(t *testing.T) {
	node := newSingleNodeRaft(t, true)
	if addr, committed := node.CommittedSelfAddress(); addr != "solo" || committed {
		t.Fatalf("before election = (%q, %v), want (solo, false)", addr, committed)
	}
	waitTestRaftLeader(t, node)
	for _, tt := range []struct {
		name      string
		id        raft.ServerID
		want      raft.ServerAddress
		committed bool
	}{
		{name: "member", id: "solo", want: "solo", committed: true},
		{name: "not in configuration", id: "absent"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			view := &RaftNode{Raft: node.Raft, logStore: node.logStore, nodeID: tt.id}
			if addr, committed := view.CommittedSelfAddress(); addr != tt.want || committed != tt.committed {
				t.Fatalf("CommittedSelfAddress() = (%q, %v), want (%q, %v)", addr, committed, tt.want, tt.committed)
			}
		})
	}
}

func TestCommittedSelfAddressPendingLogs(t *testing.T) {
	for _, tt := range []struct {
		name      string
		kind      raft.LogType
		gap       bool
		closed    bool
		committed bool
	}{
		{name: "command", kind: raft.LogCommand, committed: true},
		{name: "configuration", kind: raft.LogConfiguration},
		{name: "unreadable entry", kind: raft.LogCommand, gap: true},
		{name: "unreadable last index", kind: raft.LogCommand, closed: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			node := newSingleNodeRaft(t, true)
			waitTestRaftLeader(t, node)
			// Freeze Raft while exercising the persisted log scan.
			if err := node.Raft.Shutdown().Error(); err != nil {
				t.Fatal(err)
			}
			index := node.Raft.CommitIndex() + 1
			if tt.gap {
				index++
			}
			if err := node.logStore.StoreLog(&raft.Log{Index: index, Type: tt.kind}); err != nil {
				t.Fatal(err)
			}
			if tt.closed {
				if err := node.logStore.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if addr, committed := node.CommittedSelfAddress(); addr != "solo" || committed != tt.committed {
				t.Fatalf("CommittedSelfAddress() = (%q, %v), want (solo, %v)", addr, committed, tt.committed)
			}
		})
	}
}
