package memory

import (
	"context"
	"sync"
	"time"

	"github.com/hashicorp/raft"
)

type memberReadiness struct {
	mu          sync.Mutex
	barrierTerm uint64
	pendingTerm uint64

	probeMu sync.Mutex
	expires time.Time
	term    uint64
	leader  raft.ServerID
	state   raft.RaftState
	ready   bool
	status  string
}

// updateReadinessBarrier runs from the state watcher, independently of HTTP probes.
func (n *RaftNode) updateReadinessBarrier() {
	r := &n.memberReadiness
	r.mu.Lock()
	defer r.mu.Unlock()
	if n.Raft.State() != raft.Leader {
		r.barrierTerm, r.pendingTerm = 0, 0
		return
	}
	term := n.Raft.CurrentTerm()
	if r.barrierTerm == term || r.pendingTerm == term {
		return
	}
	r.pendingTerm = term
	// Raft shutdown resolves outstanding barriers after the state watcher stops.
	go func() {
		err := n.Barrier(memberReadyProbeTimeout)
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.pendingTerm == term {
			r.pendingTerm = 0
			if err == nil && n.Raft.State() == raft.Leader && n.Raft.CurrentTerm() == term {
				r.barrierTerm = term
			}
		}
	}()
}

// MemberReady caches a leader-relative durable FSM catch-up check for a short interval.
func (n *RaftNode) MemberReady() (bool, string) {
	r := &n.memberReadiness
	r.probeMu.Lock()
	defer r.probeMu.Unlock()
	_, leader := n.Raft.LeaderWithID()
	term, state := n.Raft.CurrentTerm(), n.Raft.State()
	if time.Now().Before(r.expires) && r.term == term && r.leader == leader && r.state == state {
		return r.ready, r.status
	}
	r.ready, r.status = n.memberReady()
	r.expires = time.Now().Add(memberReadyTTL)
	r.term, r.leader, r.state = term, leader, state
	return r.ready, r.status
}

func (n *RaftNode) memberReady() (bool, string) {
	cfg := n.Raft.GetConfiguration()
	if err := cfg.Error(); err != nil {
		return false, "not-voter"
	}
	voter := false
	for _, server := range cfg.Configuration().Servers {
		if server.ID == n.nodeID && server.Suffrage == raft.Voter {
			voter = true
			break
		}
	}
	if !voter {
		return false, "not-voter"
	}
	addr, id := n.Raft.LeaderWithID()
	if addr == "" || id == "" {
		return false, "no-leader"
	}
	term := n.Raft.CurrentTerm()
	if n.Raft.State() == raft.Leader {
		r := &n.memberReadiness
		r.mu.Lock()
		ready := r.barrierTerm == term
		r.mu.Unlock()
		if ready {
			return true, "ready"
		}
		return false, "catching-up"
	}
	if n.Raft.State() != raft.Follower || n.upgradeProbe == nil {
		return false, "catching-up"
	}
	ctx, cancel := context.WithTimeout(context.Background(), memberReadyProbeTimeout)
	defer cancel()
	peer, err := n.upgradeProbe(ctx, raft.Server{ID: id, Address: addr})
	if err != nil || ctx.Err() != nil || peer == nil || peer.ID != string(id) {
		return false, "catching-up"
	}
	applied, err := n.fsm.loadLastApplied()
	currentAddr, currentID := n.Raft.LeaderWithID()
	if err != nil || applied < peer.AppliedIndex || currentAddr != addr || currentID != id || n.Raft.CurrentTerm() != term || n.Raft.State() != raft.Follower {
		return false, "catching-up"
	}
	return true, "ready"
}
