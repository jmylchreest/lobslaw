package memory

import (
	"testing"

	"github.com/hashicorp/raft"
)

func TestStaleSelfAddress(t *testing.T) {
	node := newSingleNodeRaft(t, true)
	waitTestRaftLeader(t, node)
	for _, tt := range []struct {
		name  string
		id    raft.ServerID
		local raft.ServerAddress
		want  raft.ServerAddress
		stale bool
	}{
		{name: "match", id: "solo", local: "solo", want: "solo"},
		{name: "mismatch", id: "solo", local: "new-address", want: "solo", stale: true},
		{name: "not in configuration", id: "absent", local: "solo"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			view := &RaftNode{Raft: node.Raft, nodeID: tt.id, localAddr: tt.local}
			if addr, stale := view.StaleSelfAddress(); addr != tt.want || stale != tt.stale {
				t.Fatalf("StaleSelfAddress() = (%q, %v), want (%q, %v)", addr, stale, tt.want, tt.stale)
			}
		})
	}
}
