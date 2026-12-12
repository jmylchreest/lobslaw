package node

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

type fakeAddressMembership struct {
	leader      bool
	leaderAddr  raft.ServerAddress
	stale       bool
	leaderCalls int
	add         func(context.Context, raft.ServerID, raft.ServerAddress) error
}

func (m *fakeAddressMembership) IsLeader() bool { return m.leader }
func (m *fakeAddressMembership) LeaderAddress() raft.ServerAddress {
	m.leaderCalls++
	if m.leaderCalls == 1 {
		return ""
	}
	return m.leaderAddr
}
func (m *fakeAddressMembership) StaleSelfAddress() (raft.ServerAddress, bool) {
	if !m.stale {
		return "new", false
	}
	return "old", m.stale
}
func (m *fakeAddressMembership) AddVoterContext(ctx context.Context, id raft.ServerID, addr raft.ServerAddress) error {
	return m.add(ctx, id, addr)
}

func TestReconcileRaftAddress(t *testing.T) {
	for _, name := range []string{"leader", "follower", "no leader yet", "already matching", "retry failure", "await configuration", "cancelled"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			member := &fakeAddressMembership{stale: name != "already matching", leader: name == "leader" || name == "retry failure", leaderAddr: "leader"}
			if name != "no leader yet" {
				member.leaderCalls = 1
			}
			calls := 0
			checkAttempt := func(ctx context.Context) {
				t.Helper()
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) <= 0 {
					t.Fatal("attempt has no active deadline")
				}
				calls++
			}
			member.add = func(ctx context.Context, id raft.ServerID, addr raft.ServerAddress) error {
				checkAttempt(ctx)
				if !member.leader || id != "self" || addr != "new" {
					t.Fatalf("unexpected AddVoterContext(%q, %q)", id, addr)
				}
				if name == "retry failure" && calls == 1 {
					return errors.New("temporary failure")
				}
				member.stale = false
				return nil
			}
			join := func(ctx context.Context, leader raft.ServerAddress) error {
				checkAttempt(ctx)
				if member.leader || leader != "leader" {
					t.Fatalf("unexpected join(%q)", leader)
				}
				if name == "await configuration" && calls == 1 {
					return nil
				}
				member.stale = false
				return nil
			}
			if name == "cancelled" {
				cancel()
			}
			err := reconcileRaftAddress(ctx, member, "self", "new", join, time.Millisecond, slog.New(slog.DiscardHandler))
			if name == "cancelled" {
				if !errors.Is(err, context.Canceled) || calls != 0 {
					t.Fatalf("cancelled reconciliation: err=%v calls=%d", err, calls)
				}
				return
			}
			wantCalls := 1
			if name == "already matching" {
				wantCalls = 0
			} else if name == "retry failure" || name == "await configuration" {
				wantCalls = 2
			}
			if err != nil || member.stale || calls != wantCalls {
				t.Fatalf("reconciliation: err=%v stale=%v calls=%d, want %d calls", err, member.stale, calls, wantCalls)
			}
			if name == "no leader yet" && member.leaderCalls != 2 {
				t.Fatalf("leader checks = %d, want 2", member.leaderCalls)
			}
		})
	}
}

func TestRaftAddressReconciliationAfterRestart(t *testing.T) {
	dir := t.TempDir()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	open := func(addr raft.ServerAddress, bootstrap bool) (*memory.RaftNode, *memory.Store) {
		t.Helper()
		store, err := memory.OpenStore(filepath.Join(dir, "state.db"), key)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		_, transport := raft.NewInmemTransport(addr)
		r, err := memory.NewRaft(memory.RaftConfig{
			NodeID: "self", LocalAddr: addr, DataDir: dir,
			Bootstrap: bootstrap, Transport: transport, Logger: log,
		}, memory.NewFSM(store))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = r.Shutdown() })
		return r, store
	}
	original, store := open("old", true)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := original.WaitForLeader(ctx, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	rule := &lobslawv1.PolicyRule{Id: "preserved", Subject: "user:alice", Action: "memory:read", Resource: "*", Effect: "allow"}
	raw, err := proto.Marshal(&lobslawv1.LogEntry{
		Op: lobslawv1.LogOp_LOG_OP_PUT, Id: rule.Id,
		Payload: &lobslawv1.LogEntry_PolicyRule{PolicyRule: rule},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result, err := original.Apply(raw, 5*time.Second); err != nil || result != nil {
		t.Fatalf("apply: result=%v err=%v", result, err)
	}
	if err := original.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, reopened := open("new", false)
	n := &Node{cfg: Config{NodeID: "self", DataDir: dir}, raft: restarted, advertise: "new", log: log}
	if old, stale := restarted.StaleSelfAddress(); old != "old" || !stale {
		t.Fatalf("restart address = (%q, %v), want (old, true)", old, stale)
	}
	if err := n.establishRaftMembership(ctx); err != nil {
		t.Fatal(err)
	}
	ticker := time.NewTicker(membershipPollInterval)
	defer ticker.Stop()
	for {
		servers := restarted.ConfigurationServers()
		if len(servers) == 1 && servers[0].ID == "self" && servers[0].Address == "new" && servers[0].Suffrage == raft.Voter {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("address not reconciled: %v, servers=%v", ctx.Err(), servers)
		case <-ticker.C:
		}
	}
	if !restarted.IsLeader() {
		t.Fatal("restarted single voter is not leader")
	}
	preserved, err := reopened.Get(memory.BucketPolicyRules, rule.Id)
	if err != nil {
		t.Fatal(err)
	}
	got := new(lobslawv1.PolicyRule)
	if err := proto.Unmarshal(preserved, got); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(got, rule) {
		t.Fatalf("FSM data changed: got %v, want %v", got, rule)
	}
}
