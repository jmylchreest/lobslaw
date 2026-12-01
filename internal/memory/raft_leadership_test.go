package memory

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/raft"

	"github.com/jmylchreest/lobslaw/pkg/crypto"
)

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
