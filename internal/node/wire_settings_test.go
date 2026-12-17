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
	"github.com/jmylchreest/lobslaw/internal/settings"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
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
