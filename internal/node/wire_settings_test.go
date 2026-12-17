package node

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/hashicorp/raft"

	"github.com/jmylchreest/lobslaw/internal/lifecycle"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/settings"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func stageIndex(t *testing.T, name string) int {
	t.Helper()
	for i, s := range nodeWireStages() {
		if s.Name == name {
			return i
		}
	}
	t.Fatalf("stage %q is not registered", name)
	return -1
}

func TestLiveSettingsAreWiredBeforeTheStagesThatReadThem(t *testing.T) {
	t.Parallel()
	live := stageIndex(t, "live-settings")
	for _, later := range []string{"compute", "gateway", "console-backend"} {
		if live >= stageIndex(t, later) {
			t.Errorf("live-settings is wired after %s, which reads it at turn start", later)
		}
	}
	if live <= stageIndex(t, "raft") {
		t.Error("live-settings is wired before raft, so it has no store to read")
	}
	if g := nodeWireStages()[live].Gate; g != nil {
		t.Error("live-settings must run on every node, including those with no raft")
	}
}

func TestBudgetSourceServesTheFileWithoutLiveSettingsAndTheLiveValueWithThem(t *testing.T) {
	t.Parallel()
	n := &Node{}
	n.cfg.Compute = config.ComputeConfig{Limits: config.LimitsConfig{MaxToolCallsPerTurn: 11}}
	if got := n.budgetSource().Caps().MaxToolCalls; got != 11 {
		t.Fatalf("without live settings the cap is %d, want the file's 11", got)
	}
	if n.contextBudgetSource() != nil || n.recallLimitsSource() != nil {
		t.Fatal("without live settings the agent should keep its static budgets")
	}
	n.liveSettings = settings.NewLive(config.ComputeConfig{Limits: config.LimitsConfig{MaxToolCallsPerTurn: 4}}, nil, slog.Default())
	if got := n.budgetSource().Caps().MaxToolCalls; got != 4 {
		t.Fatalf("with live settings the cap is %d, want 4", got)
	}
	if n.contextBudgetSource() == nil || n.recallLimitsSource() == nil {
		t.Fatal("with live settings the agent should read its budgets per turn")
	}
}

func TestLiveSettingsFollowAStoredChangeOnARaftNode(t *testing.T) {
	dir := t.TempDir()
	storeKey, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	memoryKey, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.OpenStore(filepath.Join(dir, "state.db"), storeKey)
	if err != nil {
		t.Fatal(err)
	}
	fsm := memory.NewFSM(store)
	_, transport := raft.NewInmemTransport("settings-node")
	r, err := memory.NewRaft(memory.RaftConfig{NodeID: "settings-node", LocalAddr: "settings-node", DataDir: dir, Bootstrap: true, Transport: transport}, fsm)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	n := &Node{log: log, store: store, fsm: fsm, raft: r, background: lifecycle.NewGroup(log)}
	n.cfg.MemoryKey = memoryKey
	n.cfg.Compute = config.ComputeConfig{Limits: config.LimitsConfig{MaxToolCallsPerTurn: 20}}
	t.Cleanup(func() {
		_ = n.background.Stop(context.Background())
		_ = r.Shutdown()
		_ = store.Close()
	})
	waitForSettingsLeader(t, r)

	if err := n.wireLiveSettings(); err != nil {
		t.Fatal(err)
	}
	started := n.budgetSource().Caps()
	if started.MaxToolCalls != 20 {
		t.Fatalf("first snapshot cap = %d, want the file's 20", started.MaxToolCalls)
	}

	cluster := memory.NewClusterSettingsStore(r, store, memoryKey)
	next, err := cluster.Load()
	if err != nil {
		t.Fatal(err)
	}
	next.Values[settings.KeyMaxToolCalls] = memory.ClusterSetting{Value: json.RawMessage(`6`), UpdatedBy: "user:alice", UpdatedAt: time.Now().UTC()}
	if err := cluster.Save(context.Background(), next); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for n.budgetSource().Caps().MaxToolCalls != 6 {
		if time.Now().After(deadline) {
			t.Fatalf("the stored change never reached the snapshot; cap is %d", n.budgetSource().Caps().MaxToolCalls)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if started.MaxToolCalls != 20 {
		t.Fatal("a turn that started before the change was altered")
	}
}

func waitForSettingsLeader(t *testing.T, r *memory.RaftNode) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !r.IsLeader() || r.Barrier(time.Second) != nil {
		if time.Now().After(deadline) {
			t.Fatal("raft leader not ready")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestSettingsPolicyDefaultAllowsOnlyTheOperatorRole(t *testing.T) {
	t.Parallel()
	n := &Node{policyEngine: policy.NewEngine(crossOwnerTestStore(t), slog.Default()), log: slog.Default()}
	n.cfg.Functions = []types.NodeFunction{types.FunctionMemory}
	if err := n.wirePolicyDefaults(); err != nil {
		t.Fatal(err)
	}
	resource := settings.ResourcePrefix + settings.KeyMaxToolCalls
	for name, tc := range map[string]struct {
		claims *types.Claims
		action string
		want   types.Effect
	}{
		"operator":                 {&types.Claims{UserID: "alice", Roles: []string{"operator"}}, settings.ActionWrite, types.EffectAllow},
		"member":                   {&types.Claims{UserID: "bob", Roles: []string{"member"}}, settings.ActionWrite, types.EffectDeny},
		"no role":                  {&types.Claims{UserID: "carol"}, settings.ActionWrite, types.EffectDeny},
		"operator, another action": {&types.Claims{UserID: "alice", Roles: []string{"operator"}}, "settings:read-secrets", types.EffectDeny},
	} {
		d, err := n.policyEngine.Evaluate(context.Background(), tc.claims, tc.action, resource)
		if err != nil || d.Effect != tc.want {
			t.Errorf("%s: effect %q (%v), want %q", name, d.Effect, err, tc.want)
		}
		if tc.want == types.EffectAllow && d.RuleID != "default-operator-settings-write" {
			t.Errorf("%s: rule %q", name, d.RuleID)
		}
	}
	bare := &Node{policyEngine: policy.NewEngine(crossOwnerTestStore(t), slog.Default())}
	if d, _ := bare.policyEngine.Evaluate(context.Background(), &types.Claims{UserID: "alice", Roles: []string{"operator"}}, settings.ActionWrite, resource); d.Effect != types.EffectDeny {
		t.Fatalf("with no defaults wired the operator got %q; no rule must mean deny", d.Effect)
	}
}

func TestSettingsAdminIsOnlyServedWhenEveryDependencyIsWired(t *testing.T) {
	t.Parallel()
	if (&Node{}).settingsAdminOrNil() != nil {
		t.Fatal("a bare node serves settings")
	}
	n := &Node{liveSettings: settings.NewLive(config.ComputeConfig{}, nil, slog.Default())}
	n.cfg.File = &config.Config{}
	if err := n.wireSettingsService(); err != nil || n.settingsAdminOrNil() != nil {
		t.Fatal("a node with no store, policy engine or audit log serves settings")
	}
}
