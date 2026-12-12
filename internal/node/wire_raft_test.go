package node

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/discovery"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/rafttransport"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type fakeAddressMembership struct {
	leader      bool
	leaderAddr  raft.ServerAddress
	stale       bool
	committed   bool
	observe     func()
	leaderCalls int
	peers       []raft.Server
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
func (m *fakeAddressMembership) ConfigurationServers() []raft.Server { return m.peers }
func (m *fakeAddressMembership) CommittedSelfAddress() (raft.ServerAddress, bool) {
	if m.observe != nil {
		m.observe()
	}
	if !m.stale {
		return "new", m.committed
	}
	return "old", m.committed
}
func (m *fakeAddressMembership) AddVoterContext(ctx context.Context, id raft.ServerID, addr raft.ServerAddress) error {
	return m.add(ctx, id, addr)
}

func TestReconcileRaftAddress(t *testing.T) {
	for _, name := range []string{"leader", "follower", "no leader yet", "already matching", "retry failure", "await configuration", "cancelled"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			member := &fakeAddressMembership{stale: name != "already matching", leader: name == "leader" || name == "retry failure", leaderAddr: "leader", committed: true}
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
			join := func(ctx context.Context, seeds []string) error {
				checkAttempt(ctx)
				if member.leader || !slices.Equal(seeds, []string{"leader"}) {
					t.Fatalf("unexpected join(%q)", seeds)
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
			switch name {
			case "already matching":
				wantCalls = 0
			case "retry failure", "await configuration":
				wantCalls = 2
			}
			if err != nil || member.stale || !member.committed || calls != wantCalls {
				t.Fatalf("reconciliation: err=%v stale=%v calls=%d, want %d calls", err, member.stale, calls, wantCalls)
			}
			if name == "no leader yet" && member.leaderCalls != 2 {
				t.Fatalf("leader checks = %d, want 2", member.leaderCalls)
			}
		})
	}
}

func TestReconcileRaftAddressWaitsForCommit(t *testing.T) {
	for _, tt := range []struct {
		name      string
		stale     bool
		rollback  bool
		wantCalls int
	}{
		{name: "uncommitted then committed", stale: true, wantCalls: 1},
		{name: "rolled back", stale: true, rollback: true, wantCalls: 2},
		{name: "commit unknown at startup"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			member := &fakeAddressMembership{stale: tt.stale, leaderAddr: "leader", leaderCalls: 1}
			calls, uncommittedChecks := 0, 0
			member.observe = func() {
				if member.stale || member.committed {
					return
				}
				uncommittedChecks++
				if uncommittedChecks < 4 {
					return
				}
				if tt.rollback && calls == 1 {
					member.stale = true
					uncommittedChecks = 0
				} else {
					member.committed = true
				}
			}
			join := func(_ context.Context, seeds []string) error {
				if !member.stale || !slices.Equal(seeds, []string{"leader"}) {
					t.Fatalf("unexpected join: stale=%v seeds=%q", member.stale, seeds)
				}
				calls++
				member.stale = false
				return nil
			}
			err := reconcileRaftAddress(ctx, member, "self", "new", join, time.Millisecond, slog.New(slog.DiscardHandler))
			if err != nil || !member.committed || member.stale || calls != tt.wantCalls {
				t.Fatalf("reconciliation: err=%v committed=%v stale=%v calls=%d, want %d calls", err, member.committed, member.stale, calls, tt.wantCalls)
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
	if old, committed := restarted.CommittedSelfAddress(); old != "old" || committed {
		t.Fatalf("restart address = (%q, %v), want (old, false)", old, committed)
	}
	if err := n.establishRaftMembership(ctx); err != nil {
		t.Fatal(err)
	}
	ticker := time.NewTicker(membershipPollInterval)
	defer ticker.Stop()
	for {
		servers := restarted.ConfigurationServers()
		_, committed := restarted.CommittedSelfAddress()
		if committed && len(servers) == 1 && servers[0].ID == "self" && servers[0].Address == "new" && servers[0].Suffrage == raft.Voter {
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

func TestRaftAddressReconciliationFollowerRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	certDir := t.TempDir()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	listen := func() net.Listener {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		return ln
	}
	type peer struct {
		raft   *memory.RaftNode
		store  *memory.Store
		client *discovery.Client
		addr   raft.ServerAddress
		stop   func()
	}
	open := func(id, dir string, bootstrap bool, ln net.Listener) peer {
		t.Helper()
		creds := soulTestCreds(t, certDir, id)
		addr := raft.ServerAddress(ln.Addr().String())
		opts := []grpc.DialOption{grpc.WithTransportCredentials(creds.ClientCreds())}
		transport, err := rafttransport.New(rafttransport.Config{LocalAddr: addr, DialOpts: opts})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = transport.RaftTransport().(io.Closer).Close() })
		store, err := memory.OpenStore(filepath.Join(dir, "state.db"), key)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		r, err := memory.NewRaft(memory.RaftConfig{
			NodeID: id, LocalAddr: addr, DataDir: dir, Bootstrap: bootstrap,
			Transport: transport.RaftTransport(), Logger: log,
		}, memory.NewFSM(store))
		if err != nil {
			t.Fatal(err)
		}
		server := grpc.NewServer(grpc.Creds(creds.ServerCreds()))
		transport.Register(server)
		local := types.NodeInfo{ID: types.NodeID(id), Address: string(addr)}
		registry := discovery.NewRegistry()
		lobslawv1.RegisterNodeServiceServer(server, discovery.NewService(registry, local, log, nil, r))
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = server.Serve(ln)
		}()
		stop := sync.OnceFunc(func() {
			server.Stop()
			<-done
			if err := r.Shutdown(); err != nil {
				t.Error(err)
			}
			if err := store.Close(); err != nil {
				t.Error(err)
			}
		})
		t.Cleanup(stop)
		client := discovery.NewClient(local, registry, func(_ context.Context, addr string) (*grpc.ClientConn, error) {
			return grpc.NewClient(addr, opts...)
		}, log)
		return peer{raft: r, store: store, client: client, addr: addr, stop: stop}
	}
	leader := open("leader", t.TempDir(), true, listen())
	if err := leader.raft.WaitForLeader(ctx, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	followerDir := t.TempDir()
	follower := open("follower", followerDir, false, listen())
	other := open("other", t.TempDir(), false, listen())
	for _, p := range []peer{follower, other} {
		if err := p.client.JoinCluster(ctx, []string{string(leader.addr)}, discovery.DefaultDialTimeout); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(description string, ready func() bool) {
		t.Helper()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for !ready() {
			select {
			case <-ctx.Done():
				t.Fatalf("%s: %v", description, ctx.Err())
			case <-ticker.C:
			}
		}
	}
	before := applyRaftAddressRule(t, leader.raft, "before-restart")
	wait("initial replication", func() bool {
		return raftAddressRuleReplicated(follower.store, before) && raftAddressRuleReplicated(other.store, before)
	})
	// Reserve a distinct address while the old listener is still bound.
	newListener := listen()
	follower.stop()
	restarted := open("follower", followerDir, false, newListener)
	if restarted.addr == follower.addr || !restarted.raft.HadStateOnBoot() || restarted.raft.IsLeader() {
		t.Fatal("expected a persisted follower at a new address")
	}
	joinCalls := 0
	join := func(ctx context.Context, seeds []string) error {
		joinCalls++
		return restarted.client.JoinCluster(ctx, seeds, discovery.DefaultDialTimeout)
	}
	if err := reconcileRaftAddress(ctx, restarted.raft, "follower", restarted.addr, join, 10*time.Millisecond, log); err != nil {
		t.Fatal(err)
	}
	if joinCalls == 0 {
		t.Fatal("reconciliation did not use discovery JoinCluster")
	}
	wait("committed voter address on leader", func() bool {
		if _, committed := leader.raft.CommittedSelfAddress(); !committed {
			return false
		}
		servers := leader.raft.ConfigurationServers()
		if len(servers) != 3 {
			return false
		}
		for _, server := range servers {
			if server.ID == "follower" {
				return server.Address == restarted.addr && server.Suffrage == raft.Voter
			}
		}
		return false
	})
	after := applyRaftAddressRule(t, leader.raft, "after-reconciliation")
	wait("replication after reconciliation", func() bool {
		return raftAddressRuleReplicated(restarted.store, before) && raftAddressRuleReplicated(restarted.store, after)
	})
}

func applyRaftAddressRule(t *testing.T, node *memory.RaftNode, id string) *lobslawv1.PolicyRule {
	t.Helper()
	rule := &lobslawv1.PolicyRule{Id: id, Subject: "user:alice", Action: "memory:read", Resource: "*", Effect: "allow"}
	raw, err := proto.Marshal(&lobslawv1.LogEntry{
		Op: lobslawv1.LogOp_LOG_OP_PUT, Id: id,
		Payload: &lobslawv1.LogEntry_PolicyRule{PolicyRule: rule},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result, err := node.Apply(raw, 5*time.Second); err != nil || result != nil {
		t.Fatalf("apply %s: result=%v err=%v", id, result, err)
	}
	return rule
}

func raftAddressRuleReplicated(store *memory.Store, rule *lobslawv1.PolicyRule) bool {
	raw, err := store.Get(memory.BucketPolicyRules, rule.Id)
	if err != nil {
		return false
	}
	got := new(lobslawv1.PolicyRule)
	return proto.Unmarshal(raw, got) == nil && proto.Equal(got, rule)
}

func TestReconcileSeeds(t *testing.T) {
	peers := []raft.Server{{ID: "self", Address: "stale"}, {ID: "a", Address: "a:7443"}, {ID: "b", Address: "b:7443"}}
	for _, tt := range []struct {
		name   string
		leader raft.ServerAddress
		want   []string
	}{
		{name: "leader known", leader: "leader:7443", want: []string{"leader:7443"}},
		{name: "no leader uses other members", want: []string{"a:7443", "b:7443"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			member := &fakeAddressMembership{leaderAddr: tt.leader, leaderCalls: 1, peers: peers}
			if got := reconcileSeeds(member, "self"); !slices.Equal(got, tt.want) {
				t.Fatalf("reconcileSeeds() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestReconcileAttemptTriesEverySeed(t *testing.T) {
	member := &fakeAddressMembership{leaderCalls: 1, peers: []raft.Server{{ID: "self"}, {ID: "a", Address: "a:7443"}, {ID: "b", Address: "b:7443"}}}
	var tried []string
	join := func(ctx context.Context, seeds []string) error {
		tried = append(tried, seeds...)
		if seeds[0] == "a:7443" {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	if err := reconcileAttempt(t.Context(), member, "self", "new", join); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(tried, []string{"a:7443", "b:7443"}) {
		t.Fatalf("tried %q, want both seeds", tried)
	}
}
