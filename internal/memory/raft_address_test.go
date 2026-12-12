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

func TestCommittedSelfAddressReadsConsistently(t *testing.T) {
	for _, tt := range []struct {
		name      string
		reads     []raft.ServerAddress
		commit    uint64
		pending   bool
		committed bool
	}{
		{name: "committed", reads: []raft.ServerAddress{"new", "new"}, commit: 5, committed: true},
		{name: "configuration pending", reads: []raft.ServerAddress{"new", "new"}, commit: 5, pending: true},
		{name: "commit unknown", reads: []raft.ServerAddress{"new", "new"}},
		{name: "rolled back during check", reads: []raft.ServerAddress{"new", "old"}, commit: 6},
		{name: "not a member", reads: []raft.ServerAddress{"", ""}, commit: 5},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			self := func() raft.ServerAddress {
				addr := tt.reads[calls]
				calls++
				return addr
			}
			addr, committed := committedSelfAddress(self, func() uint64 { return tt.commit }, func(uint64) bool { return tt.pending })
			if addr != tt.reads[0] || committed != tt.committed {
				t.Fatalf("committedSelfAddress() = (%q, %v), want (%q, %v)", addr, committed, tt.reads[0], tt.committed)
			}
		})
	}
}

func TestConfigurationAbove(t *testing.T) {
	for _, tt := range []struct {
		name    string
		kind    raft.LogType
		gap     bool
		pending bool
	}{
		{name: "command", kind: raft.LogCommand},
		{name: "configuration", kind: raft.LogConfiguration, pending: true},
		{name: "unreadable entry", kind: raft.LogCommand, gap: true, pending: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			node := newSingleNodeRaft(t, true)
			waitTestRaftLeader(t, node)
			// Freeze Raft while exercising the persisted log scan.
			if err := node.Raft.Shutdown().Error(); err != nil {
				t.Fatal(err)
			}
			commit := node.Raft.CommitIndex()
			index := commit + 1
			if tt.gap {
				index++
			}
			if err := node.logStore.StoreLog(&raft.Log{Index: index, Type: tt.kind}); err != nil {
				t.Fatal(err)
			}
			if got := node.configurationAbove(commit); got != tt.pending {
				t.Fatalf("configurationAbove() = %v, want %v", got, tt.pending)
			}
		})
	}
}
