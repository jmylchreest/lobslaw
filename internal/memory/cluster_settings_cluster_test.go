package memory_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jmylchreest/lobslaw/internal/audit"
	"github.com/jmylchreest/lobslaw/internal/discovery"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/settings"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	"github.com/jmylchreest/lobslaw/pkg/mtls"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/rafttransport"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

const (
	settingsWait     = 5 * time.Second
	settingsElection = 20 * time.Second
	fileToolCalls    = 20
)

// settingsVoter is one voter that can be stopped and started again over the same data.
type settingsVoter struct {
	t         *testing.T
	id        string
	index     int
	addr      string
	statePath string
	raftDir   string
	storeKey  crypto.Key
	certDir   string
	caPath    string

	server *grpc.Server
	raft   *memory.RaftNode
	store  *memory.Store
	fsm    *memory.FSM
	live   *settings.Live
	audit  *audit.AuditLog
	admin  *settings.Admin
	cancel context.CancelFunc
	up     bool

	// auditDown makes this voter's audit log refuse entries, as a failing sink would.
	auditDown atomic.Bool
	// noSinks makes this voter report an audit log with nothing to write to.
	noSinks atomic.Bool

	// restores counts snapshot restores applied since the last start.
	restores atomic.Int32
}

type settingsCluster struct {
	t          *testing.T
	voters     []*settingsVoter
	clusterKey crypto.Key
}

func newSettingsCluster(t *testing.T) *settingsCluster {
	t.Helper()
	certDir, caCert, caKey, caPath := newClusterCA(t)
	clusterKey, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	c := &settingsCluster{t: t, clusterKey: clusterKey}
	for i := range 3 {
		v := newSettingsVoter(t, i, certDir, caPath, caCert, caKey)
		c.voters = append(c.voters, v)
	}
	t.Cleanup(func() {
		for _, v := range c.voters {
			v.stop()
		}
	})
	for _, v := range c.voters {
		v.start(c.clusterKey)
	}
	nodes := make([]*clusterNode, len(c.voters))
	for i, v := range c.voters {
		nodes[i] = &clusterNode{id: v.id, index: i, addr: v.addr, raft: v.raft}
	}
	bootstrapAndJoin(t, nodes)
	return c
}

func newSettingsVoter(t *testing.T, index int, certDir, caPath string, caCert *x509.Certificate, caKey ed25519.PrivateKey) *settingsVoter {
	t.Helper()
	id := fmt.Sprintf("node-%d", index)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	certPEM, keyPEM, err := mtls.SignNodeCert(caCert, caKey, mtls.SignOpts{NodeID: id})
	if err != nil {
		t.Fatal(err)
	}
	if err := mtls.WriteNodeFiles(filepath.Join(certDir, id+".cert.pem"), filepath.Join(certDir, id+".key.pem"), certPEM, keyPEM); err != nil {
		t.Fatal(err)
	}
	storeKey, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	return &settingsVoter{t: t, id: id, index: index, addr: addr, statePath: filepath.Join(dir, "state.db"), raftDir: filepath.Join(dir, "raft"),
		storeKey: storeKey, certDir: certDir, caPath: caPath}
}

func (v *settingsVoter) start(clusterKey crypto.Key) {
	v.t.Helper()
	var ln net.Listener
	var err error
	for range 50 {
		if ln, err = net.Listen("tcp", v.addr); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		v.t.Fatalf("%s: relisten on %s: %v", v.id, v.addr, err)
	}
	creds, err := mtls.LoadNodeCreds(v.caPath, filepath.Join(v.certDir, v.id+".cert.pem"), filepath.Join(v.certDir, v.id+".key.pem"))
	if err != nil {
		v.t.Fatal(err)
	}
	v.server = grpc.NewServer(grpc.Creds(creds.ServerCreds()))
	if v.store, err = memory.OpenStore(v.statePath, v.storeKey); err != nil {
		v.t.Fatal(err)
	}
	v.fsm = memory.NewFSM(v.store)
	file := config.ComputeConfig{Limits: config.LimitsConfig{MaxToolCallsPerTurn: fileToolCalls}}
	v.live = settings.NewLive(file, memory.NewClusterSettingsStore(nil, v.store, clusterKey), slog.New(slog.NewTextHandler(io.Discard, nil)))
	v.restores.Store(0)
	v.fsm.SetIntegrationSettingsChangeCallback(func(id string) {
		if id == "" {
			v.restores.Add(1)
		}
		v.live.OnSettingsChange(id)
	})
	ctx, cancel := context.WithCancel(context.Background())
	v.cancel = cancel
	go v.live.Run(ctx)

	transport, err := rafttransport.New(rafttransport.Config{
		LocalAddr: raft.ServerAddress(v.addr),
		DialOpts:  []grpc.DialOption{grpc.WithTransportCredentials(clientCredsFor(v.t, v.certDir, v.index))},
	})
	if err != nil {
		v.t.Fatal(err)
	}
	transport.Register(v.server)
	if v.raft, err = memory.NewRaft(memory.RaftConfig{NodeID: v.id, LocalAddr: raft.ServerAddress(v.addr), DataDir: v.raftDir, Transport: transport.RaftTransport()}, v.fsm); err != nil {
		v.t.Fatal(err)
	}
	lobslawv1.RegisterNodeServiceServer(v.server, discovery.NewService(discovery.NewRegistry(), types.NodeInfo{ID: types.NodeID(v.id), Address: v.addr}, nil, nil, v.raft))
	v.raft.SetLeaderDialer(func(_ context.Context, addr string) (*grpc.ClientConn, error) {
		return grpc.NewClient(addr, grpc.WithTransportCredentials(clientCredsFor(v.t, v.certDir, v.index)))
	})
	v.wireSettingsAdmin(clusterKey)
	go func() { _ = v.server.Serve(ln) }()
	v.up = true
	if err := v.live.Reload(); err != nil {
		v.t.Fatalf("%s: first snapshot: %v", v.id, err)
	}
}

// wireSettingsAdmin gives the voter a real audit log (local file then Raft, as a node builds it) and the settings admin and leader service over it.
func (v *settingsVoter) wireSettingsAdmin(clusterKey crypto.Key) {
	v.t.Helper()
	local, err := audit.NewLocalSink(audit.LocalConfig{Path: filepath.Join(filepath.Dir(v.statePath), "audit", "audit.jsonl")})
	if err != nil {
		v.t.Fatal(err)
	}
	raftSink, err := audit.NewRaftSink(audit.RaftConfig{Raft: v.raft, Store: v.store})
	if err != nil {
		v.t.Fatal(err)
	}
	if v.audit, err = audit.NewAuditLog(context.Background(), audit.Config{Sinks: []audit.AuditSink{local, raftSink}}); err != nil {
		v.t.Fatal(err)
	}
	v.admin = &settings.Admin{
		File:  &config.Config{Compute: config.ComputeConfig{Limits: config.LimitsConfig{MaxToolCallsPerTurn: fileToolCalls}}},
		Live:  v.live,
		Store: v.settings(clusterKey),
		Authorize: func(_ context.Context, c *types.Claims, action, resource string) (policy.Decision, error) {
			if action == settings.ActionWrite && slices.Contains(c.Roles, "operator") {
				return policy.Decision{Effect: types.EffectAllow, RuleID: "default-operator-settings-write"}, nil
			}
			return policy.Decision{Effect: types.EffectDeny}, nil
		},
		Audit: func(ctx context.Context, e types.AuditEntry) error {
			if v.auditDown.Load() {
				return errors.New("audit sink down")
			}
			return v.audit.Append(ctx, e)
		},
		IsLeader: v.raft.IsLeader,
		Forward:  settings.NewForwarder(v.raft.LeaderConn),
		Ready:    func() bool { return !v.noSinks.Load() && len(v.audit.Sinks()) > 0 },
	}
	lobslawv1.RegisterSettingsServiceServer(v.server, &settings.Server{Admin: v.admin})
}

// auditActions is every settings audit entry this voter's Raft replica holds, as "action outcome actor" lines.
func (v *settingsVoter) auditActions() []string {
	v.t.Helper()
	entries, err := v.audit.Query(context.Background(), "raft", types.AuditFilter{})
	if err != nil {
		v.t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Action+" "+e.Argv[len(e.Argv)-1]+" "+e.ActorScope)
	}
	return out
}

func (v *settingsVoter) localEntries() int {
	v.t.Helper()
	entries, err := v.audit.Query(context.Background(), "local", types.AuditFilter{})
	if err != nil {
		v.t.Fatal(err)
	}
	return len(entries)
}

func (v *settingsVoter) stop() {
	if !v.up {
		return
	}
	v.up = false
	v.cancel()
	_ = v.audit.Close()
	_ = v.raft.Shutdown()
	v.server.Stop()
	_ = v.store.Close()
}

func (v *settingsVoter) settings(clusterKey crypto.Key) *memory.ClusterSettingsStore {
	return memory.NewClusterSettingsStore(v.raft, v.store, clusterKey)
}

func (c *settingsCluster) running() []*settingsVoter {
	var out []*settingsVoter
	for _, v := range c.voters {
		if v.up {
			out = append(out, v)
		}
	}
	return out
}

func (c *settingsCluster) waitLeader() *settingsVoter {
	c.t.Helper()
	var leader *settingsVoter
	waitFor(c.t, settingsElection, func() bool {
		leader = nil
		for _, v := range c.running() {
			if v.raft.IsLeader() {
				leader = v
			}
		}
		if leader == nil {
			return false
		}
		for _, v := range c.running() {
			if v.raft.LeaderAddress() == "" {
				return false
			}
		}
		return true
	}, "no leader among the running voters")
	return leader
}

func (c *settingsCluster) follower() *settingsVoter {
	c.t.Helper()
	leader := c.waitLeader()
	for _, v := range c.running() {
		if v != leader {
			return v
		}
	}
	c.t.Fatal("no follower")
	return nil
}

// set writes one tool-call override from v, reading the current revision first as a caller must.
func (c *settingsCluster) set(v *settingsVoter, key string, value int) error {
	c.t.Helper()
	store := v.settings(c.clusterKey)
	cur, err := store.Load()
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(value)
	cur.Values[key] = memory.ClusterSetting{Value: raw, UpdatedBy: "user:alice", UpdatedAt: time.Now().UTC()}
	return store.Save(context.Background(), cur)
}

func (c *settingsCluster) waitEveryVoter(wantRevision uint64, wantCalls int, why string) {
	c.t.Helper()
	for _, v := range c.running() {
		waitFor(c.t, settingsWait, func() bool {
			stored, err := v.settings(c.clusterKey).Load()
			snap := v.live.Current()
			return err == nil && stored.Revision == wantRevision && snap.Revision() == wantRevision && snap.Caps().MaxToolCalls == wantCalls
		}, fmt.Sprintf("%s: %s did not reach revision %d with a cap of %d", why, v.id, wantRevision, wantCalls))
	}
}

func TestClusterSettingsAcrossThreeVoters(t *testing.T) {
	if testing.Short() {
		t.Skip("multi-node raft integration")
	}
	c := newSettingsCluster(t)
	const key = settings.KeyMaxToolCalls

	t.Run("a save on a follower reaches every voter's snapshot while an earlier turn keeps its cap", func(t *testing.T) {
		earlier := make([]turn.BudgetCaps, len(c.voters))
		for i, v := range c.voters {
			earlier[i] = turn.BudgetSource(v.live.Caps).Caps()
			if earlier[i].MaxToolCalls != fileToolCalls {
				t.Fatalf("%s starts with a cap of %d, want the file's %d", v.id, earlier[i].MaxToolCalls, fileToolCalls)
			}
		}
		if err := c.set(c.follower(), key, 5); err != nil {
			t.Fatal(err)
		}
		c.waitEveryVoter(1, 5, "follower save")
		for i, v := range c.voters {
			if earlier[i].MaxToolCalls != fileToolCalls {
				t.Fatalf("%s: the turn that started earlier now has %d", v.id, earlier[i].MaxToolCalls)
			}
		}
	})

	t.Run("a stale revision is refused from any voter", func(t *testing.T) {
		store := c.follower().settings(c.clusterKey)
		stale := memory.ClusterSettings{Revision: 0, Values: map[string]memory.ClusterSetting{key: {Value: json.RawMessage(`99`)}}}
		if err := store.Save(context.Background(), stale); !errors.Is(err, memory.ErrClaimConflict) {
			t.Fatalf("stale save = %v, want ErrClaimConflict", err)
		}
	})

	t.Run("nothing is stored in clear text on any voter", func(t *testing.T) {
		for _, v := range c.voters {
			raw, err := v.store.Get(memory.BucketIntegrationSettings, memory.ClusterSettingsID())
			if err != nil || containsAny(raw, key, "alice") {
				t.Fatalf("%s: stored record readable or missing: %v", v.id, err)
			}
		}
	})

	t.Run("the value survives losing the leader", func(t *testing.T) {
		old := c.waitLeader()
		old.stop()
		c.waitLeader()
		c.waitEveryVoter(1, 5, "after failover")
		if err := c.set(c.follower(), key, 6); err != nil {
			t.Fatalf("save after failover: %v", err)
		}
		c.waitEveryVoter(2, 6, "write after failover")
		old.start(c.clusterKey)
		c.waitEveryVoter(2, 6, "old leader rejoined")
	})

	t.Run("the value survives a restart", func(t *testing.T) {
		v := c.follower()
		v.stop()
		v.start(c.clusterKey)
		if got := v.live.Caps().MaxToolCalls; got != 6 {
			t.Fatalf("%s rebuilt its first snapshot with a cap of %d, want 6", v.id, got)
		}
		c.waitLeader()
		c.waitEveryVoter(2, 6, "after restart")
	})

	t.Run("the value survives a restore from a raft snapshot with no state.db", func(t *testing.T) {
		v := c.follower()
		waitFor(t, settingsWait, func() bool { return v.raft.Raft.Snapshot().Error() == nil }, v.id+" could not take a raft snapshot")
		v.stop()
		if err := os.Remove(v.statePath); err != nil {
			t.Fatal(err)
		}
		v.start(c.clusterKey)
		c.waitLeader()
		waitFor(t, settingsWait, func() bool { return v.restores.Load() > 0 }, v.id+" never restored from the raft snapshot")
		c.waitEveryVoter(2, 6, "after snapshot restore")
	})

	t.Run("a later change still replicates after all of that", func(t *testing.T) {
		if err := c.set(c.waitLeader(), key, 7); err != nil {
			t.Fatal(err)
		}
		c.waitEveryVoter(3, 7, "final change")
	})
}

func containsAny(raw []byte, needles ...string) bool {
	return slices.ContainsFunc(needles, func(n string) bool { return bytes.Contains(raw, []byte(n)) })
}

func (c *settingsCluster) waitAudit(want []string, why string) {
	c.t.Helper()
	for _, v := range c.running() {
		waitFor(c.t, settingsWait, func() bool { return slices.Equal(v.auditActions(), want) },
			fmt.Sprintf("%s: %s has raft audit %v, want %v", why, v.id, v.auditActions(), want))
	}
}

func (c *settingsCluster) verifyChains(why string) {
	c.t.Helper()
	for _, v := range c.running() {
		results, err := v.audit.VerifyChain(context.Background(), "")
		if err != nil {
			c.t.Fatalf("%s: %s verify: %v", why, v.id, err)
		}
		for sink, r := range results {
			if !r.OK {
				c.t.Errorf("%s: %s %s chain broken at %s", why, v.id, sink, r.FirstBreakID)
			}
		}
	}
}

func TestSettingsAdminWritesOnAFollowerAreAuditedOnceByTheLeader(t *testing.T) {
	if testing.Short() {
		t.Skip("multi-node raft integration")
	}
	c := newSettingsCluster(t)
	leader, follower := c.waitLeader(), c.follower()
	ctx := context.Background()
	operator := &types.Claims{UserID: "alice", Roles: []string{"operator"}}
	member := &types.Claims{UserID: "bob"}

	change, err := follower.admin.Set(ctx, operator, settings.KeyMaxToolCalls, 4, 0)
	if err != nil || change.Revision != 1 || change.After != 4 {
		t.Fatalf("set on a follower = %+v, %v", change, err)
	}
	c.waitEveryVoter(1, 4, "follower admin write")
	c.waitAudit([]string{"settings.set outcome=admitted user:alice", "settings.set outcome=success user:alice"}, "one write")
	if got := follower.localEntries(); got != 0 {
		t.Fatalf("the follower wrote %d local audit entries for a write the leader owns", got)
	}
	if got := leader.localEntries(); got != 2 {
		t.Fatalf("the leader has %d local audit entries, want 2", got)
	}
	c.verifyChains("after a forwarded write")

	if _, err := follower.admin.Set(ctx, operator, settings.KeyMaxToolCalls, 5, 0); !errors.Is(err, memory.ErrClaimConflict) {
		t.Fatalf("stale write on a follower = %v, want a conflict", err)
	}
	if _, err := follower.admin.Set(ctx, member, settings.KeyMaxToolCalls, 6, 1); !errors.Is(err, settings.ErrForbidden) {
		t.Fatalf("forwarded denial = %v, want ErrForbidden", err)
	}
	if _, err := follower.admin.Set(ctx, operator, "compute.limits.max_tool_calls_per_turn\nforged", 6, 1); !errors.Is(err, settings.ErrNotTier1) {
		t.Fatalf("junk key = %v, want ErrNotTier1", err)
	}
	c.waitAudit([]string{
		"settings.set outcome=admitted user:alice", "settings.set outcome=success user:alice",
		"settings.set outcome=denied user:bob",
	}, "a conflict and a junk key are not audited, a denial is")

	change, err = follower.admin.Clear(ctx, operator, settings.KeyMaxToolCalls, 1)
	if err != nil || change.After != fileToolCalls {
		t.Fatalf("clear on a follower = %+v, %v", change, err)
	}
	c.waitEveryVoter(2, fileToolCalls, "follower admin clear")
	c.waitAudit([]string{
		"settings.set outcome=admitted user:alice", "settings.set outcome=success user:alice",
		"settings.set outcome=denied user:bob",
		"settings.clear outcome=admitted user:alice", "settings.clear outcome=success user:alice",
	}, "a clear")
	c.verifyChains("after the clear")

	conn, err := follower.raft.LeaderConn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = lobslawv1.NewSettingsServiceClient(conn).ChangeSetting(ctx, &lobslawv1.ChangeSettingRequest{
		Identity: &lobslawv1.ConsoleIdentity{Claims: turn.ClaimsToProto(operator), Principal: "user:mallory"},
		Key:      settings.KeyMaxToolCalls, Value: 3, Revision: 2,
	})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("claims that do not match their principal = %v, want InvalidArgument", err)
	}
}

func TestSettingsWriteIsRefusedWhenTheLeaderCannotAuditIt(t *testing.T) {
	if testing.Short() {
		t.Skip("multi-node raft integration")
	}
	c := newSettingsCluster(t)
	leader, follower := c.waitLeader(), c.follower()
	operator := &types.Claims{UserID: "alice", Roles: []string{"operator"}}

	leader.auditDown.Store(true)
	if _, err := follower.admin.Set(context.Background(), operator, settings.KeyMaxToolCalls, 4, 0); !errors.Is(err, settings.ErrUnavailable) {
		t.Fatalf("set with the leader's audit down = %v, want ErrUnavailable", err)
	}
	c.waitEveryVoter(0, fileToolCalls, "a refused write must change nothing")
	c.waitAudit(nil, "a refused write is not audited")

	leader.auditDown.Store(false)
	if _, err := follower.admin.Set(context.Background(), operator, settings.KeyMaxToolCalls, 4, 0); err != nil {
		t.Fatalf("set once the audit is back = %v", err)
	}
	c.waitEveryVoter(1, 4, "retry")
}

func TestSettingsAreNotServedByANodeWithNoAuditSink(t *testing.T) {
	if testing.Short() {
		t.Skip("multi-node raft integration")
	}
	c := newSettingsCluster(t)
	follower := c.follower()
	follower.noSinks.Store(true)
	operator := &types.Claims{UserID: "alice", Roles: []string{"operator"}}
	if _, err := follower.admin.Set(context.Background(), operator, settings.KeyMaxToolCalls, 4, 0); !errors.Is(err, settings.ErrNotConfigured) {
		t.Fatalf("set = %v, want ErrNotConfigured", err)
	}
	if _, err := follower.admin.List(context.Background(), operator); !errors.Is(err, settings.ErrNotConfigured) {
		t.Fatalf("list = %v, want ErrNotConfigured", err)
	}
	c.waitEveryVoter(0, fileToolCalls, "nothing was written")
}
