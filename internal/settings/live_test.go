package settings

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
)

type fakeSource struct {
	mu     sync.Mutex
	stored memory.ClusterSettings
	err    error
}

func (f *fakeSource) Load() (memory.ClusterSettings, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stored, f.err
}

func (f *fakeSource) set(rev uint64, kv map[string]int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stored = memory.ClusterSettings{Revision: rev, Values: map[string]memory.ClusterSetting{}}
	for k, v := range kv {
		raw, _ := json.Marshal(v)
		f.stored.Values[k] = memory.ClusterSetting{Value: raw, UpdatedBy: "user:alice", UpdatedAt: time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)}
	}
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func fileConfig() config.ComputeConfig {
	tail := 2000
	return config.ComputeConfig{
		Limits:  config.LimitsConfig{MaxToolCallsPerTurn: 20},
		Context: config.ContextConfig{TailTokens: &tail},
	}
}

func TestStoredValuesWinOverTheFile(t *testing.T) {
	src := &fakeSource{}
	live := NewLive(fileConfig(), src, quiet())
	if got := live.Caps().MaxToolCalls; got != 20 {
		t.Fatalf("file cap = %d, want 20", got)
	}
	src.set(3, map[string]int64{KeyMaxToolCalls: 7, KeyTailTokens: 900, KeyMaxRecall: 4, KeyMaxRecallTokens: 1500})
	if err := live.Reload(); err != nil {
		t.Fatal(err)
	}
	snap := live.Current()
	recall, recallTokens := snap.RecallLimits()
	if snap.Caps().MaxToolCalls != 7 || snap.ContextBudget().TailTokens != 900 || recall != 4 || recallTokens != 1500 || snap.Revision() != 3 {
		t.Fatalf("snapshot = %+v recall=%d/%d rev=%d", snap, recall, recallTokens, snap.Revision())
	}
	if snap.ContextBudget().HistoryToolResultBytes != compute.DefaultHistoryToolResultBytes {
		t.Fatal("an unrelated context field changed")
	}
	src.set(4, nil)
	if err := live.Reload(); err != nil {
		t.Fatal(err)
	}
	if got := live.Caps().MaxToolCalls; got != 20 {
		t.Fatalf("after clearing the override the cap is %d, want the file's 20", got)
	}
}

// The deprecated [compute.budgets] block also carries spend and egress caps; a live tool-call value must leave them alone.
func TestLiveToolCallsKeepTheDeprecatedBudgetBridgeCaps(t *testing.T) {
	file := config.ComputeConfig{Budgets: config.BudgetsConfig{MaxToolCallsPerTurn: 9, MaxSpendUSDPerTurn: 1.5, MaxEgressBytesPerTurn: 4096}}
	src := &fakeSource{}
	live := NewLive(file, src, quiet())
	src.set(1, map[string]int64{KeyMaxToolCalls: 12})
	if err := live.Reload(); err != nil {
		t.Fatal(err)
	}
	if got, want := live.Caps(), (turn.BudgetCaps{MaxToolCalls: 12, MaxSpendUSD: 1.5, MaxEgressBytes: 4096}); got != want {
		t.Fatalf("caps = %+v, want %+v", got, want)
	}
}

func TestInvalidStoredValuesAreIgnoredAndTheFileValueHolds(t *testing.T) {
	src := &fakeSource{}
	live := NewLive(fileConfig(), src, quiet())
	src.set(1, map[string]int64{KeyMaxToolCalls: 100000, KeyMaxRecall: 0, "cluster.data_dir": 5, "auth.jwt_secret_ref": 1})
	if err := live.Reload(); err != nil {
		t.Fatal(err)
	}
	if got := live.Caps().MaxToolCalls; got != 20 {
		t.Fatalf("out-of-bounds stored cap took effect: %d", got)
	}
	if n := len(slicesOf(live.Current())); n != 0 {
		t.Fatalf("%d invalid overrides applied", n)
	}
	src.stored.Values[KeyMaxToolCalls] = memory.ClusterSetting{Value: json.RawMessage(`"thirty"`)}
	if err := live.Reload(); err != nil || live.Caps().MaxToolCalls != 20 {
		t.Fatalf("non-numeric stored value: err=%v cap=%d", err, live.Caps().MaxToolCalls)
	}
}

func slicesOf(s *Snapshot) []string {
	var keys []string
	for k := range s.Overrides() {
		keys = append(keys, k)
	}
	return keys
}

func TestReloadKeepsThePreviousSnapshotWhenTheStoreFails(t *testing.T) {
	src := &fakeSource{}
	live := NewLive(fileConfig(), src, quiet())
	src.set(1, map[string]int64{KeyMaxToolCalls: 7})
	if err := live.Reload(); err != nil {
		t.Fatal(err)
	}
	src.err = errors.New("store unavailable")
	if err := live.Reload(); err == nil {
		t.Fatal("reload error was swallowed")
	}
	if got := live.Caps().MaxToolCalls; got != 7 {
		t.Fatalf("cap fell back to %d on a failed reload, want 7", got)
	}
}

func TestOnlyTheClusterRecordTriggersAReload(t *testing.T) {
	src := &fakeSource{}
	live := NewLive(fileConfig(), src, quiet())
	src.set(1, map[string]int64{KeyMaxToolCalls: 7})
	live.OnSettingsChange("some-connector-record")
	select {
	case <-live.kick:
		t.Fatal("a connector record queued a reload")
	default:
	}
	live.OnSettingsChange(memory.ClusterSettingsID())
	live.OnSettingsChange(memory.ClusterSettingsID())
	if len(live.kick) != 1 {
		t.Fatalf("%d reloads queued, want 1 (coalesced)", len(live.kick))
	}
	<-live.kick
	live.OnSettingsChange("")
	if len(live.kick) != 1 {
		t.Fatal("a snapshot restore did not queue a reload")
	}
}

// A turn reads the caps once as it starts, so a change landing while it runs does not reach it.
func TestRunningTurnKeepsItsCapsWhileTheNextTurnGetsTheNewOnes(t *testing.T) {
	src := &fakeSource{}
	live := NewLive(fileConfig(), src, quiet())
	ctx := t.Context()
	go live.Run(ctx)

	source := turn.BudgetSource(live.Caps)
	startedBefore := source.Caps()
	src.set(1, map[string]int64{KeyMaxToolCalls: 5})
	live.OnSettingsChange(memory.ClusterSettingsID())
	deadline := time.Now().Add(2 * time.Second)
	for source.Caps().MaxToolCalls != 5 {
		if time.Now().After(deadline) {
			t.Fatal("the new cap never reached the next turn")
		}
		time.Sleep(time.Millisecond)
	}
	if startedBefore.MaxToolCalls != 20 {
		t.Fatalf("the turn that started earlier saw %d, want its original 20", startedBefore.MaxToolCalls)
	}
	budget, err := compute.NewTurnBudget(startedBefore)
	if err != nil {
		t.Fatal(err)
	}
	for range 20 {
		if d := budget.RecordToolCall(); !d.Within {
			t.Fatal("the earlier turn was cut short by the new, lower cap")
		}
	}
}

func TestDifferencesListOnlyValuesThatDifferFromTheFile(t *testing.T) {
	file := fileConfig()
	src := &fakeSource{}
	src.set(2, map[string]int64{KeyMaxToolCalls: 20, KeyTailTokens: 900, "gateway.egress": 1})
	diffs, ignored := Differences(&file, src.stored)
	if len(diffs) != 1 || diffs[0].Key != KeyTailTokens || diffs[0].File != 2000 || diffs[0].Stored != 900 {
		t.Fatalf("diffs = %+v", diffs)
	}
	if len(ignored) != 1 || ignored[0] != "gateway.egress" {
		t.Fatalf("ignored = %v", ignored)
	}
	if line := diffs[0].Describe(); !strings.Contains(line, "file 2000, stored 900 by user:alice at 2026-12-17T09:00:00Z") {
		t.Fatalf("describe = %q", line)
	}
}

func TestPerTurnReadsDoNotAllocate(t *testing.T) {
	live := NewLive(fileConfig(), &fakeSource{}, quiet())
	source := turn.BudgetSource(live.Caps)
	allocs := testing.AllocsPerRun(1000, func() {
		_ = source.Caps()
		_ = live.ContextBudget()
		_, _ = live.RecallLimits()
	})
	if allocs != 0 {
		t.Fatalf("a turn-start read allocates %v times", allocs)
	}
}

func BenchmarkTurnStartRead(b *testing.B) {
	live := NewLive(fileConfig(), &fakeSource{}, quiet())
	source := turn.BudgetSource(live.Caps)
	b.ReportAllocs()
	var sink int
	for b.Loop() {
		caps := source.Caps()
		budget := live.ContextBudget()
		recall, recallTokens := live.RecallLimits()
		sink += caps.MaxToolCalls + budget.TailTokens + recall + recallTokens
	}
	_ = sink
}

func BenchmarkTurnStartReadParallelWithReloads(b *testing.B) {
	src := &fakeSource{}
	src.set(1, map[string]int64{KeyMaxToolCalls: 7})
	live := NewLive(fileConfig(), src, quiet())
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				_ = live.Reload()
			}
		}
	}()
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		var sink int
		for pb.Next() {
			sink += live.Caps().MaxToolCalls
		}
		_ = sink
	})
	close(stop)
	<-done
}
