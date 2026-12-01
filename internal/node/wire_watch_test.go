package node_test

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/internal/node"
	"github.com/jmylchreest/lobslaw/internal/watch"
	"github.com/jmylchreest/lobslaw/pkg/config"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// A real probe turn: the agent loop runs, watch_report executes as a builtin, the handler reads it back, and a
// node with no channel to tell anyone keeps the change unrecorded so it is detected again.
func TestWatchProbeRunsThroughTheRealAgentLoop(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping watch boot integration in short mode")
	}
	const state = "price: £212.00"

	var mu sync.Mutex
	var offered []string
	provider := compute.NewMockProviderFunc(func(req compute.ChatRequest, _ int) (compute.MockResponse, error) {
		if slices.ContainsFunc(req.Messages, func(m compute.Message) bool { return m.Role == "tool" }) {
			return compute.MockResponse{Content: "reported"}, nil
		}
		if !slices.ContainsFunc(req.Tools, func(tl compute.Tool) bool { return tl.Name == watch.ReportTool }) {
			return compute.MockResponse{Content: "ok"}, nil
		}
		mu.Lock()
		for _, tl := range req.Tools {
			offered = append(offered, tl.Name)
		}
		mu.Unlock()
		return compute.MockResponse{ToolCalls: []compute.ToolCall{
			{ID: "w1", Name: "watch_create", Arguments: `{"subject":"more","prompt":"again"}`},
			{ID: "r1", Name: watch.ReportTool, Arguments: `{"state":"` + state + `","summary":"It is £212."}`},
		}}, nil
	})

	tmp := t.TempDir()
	n, err := node.New(node.Config{
		NodeID: "watch-node",
		Functions: []types.NodeFunction{
			types.FunctionMemory, types.FunctionPolicy, types.FunctionStorage, types.FunctionCompute,
		},
		ListenAddr:     "127.0.0.1:0",
		DataDir:        filepath.Join(tmp, "data"),
		Bootstrap:      true,
		SnapshotTarget: "storage:test-backup",
		Creds:          signNodeCert(t, filepath.Join(tmp, "certs"), "watch-node"),
		MemoryKey:      mustKey(t),
		LLMProvider:    provider,
		// Registers web_search, so the offered list can be checked against the whole allow-list; nothing is ever searched.
		Compute: config.ComputeConfig{SearchProviders: []config.SearchProviderConfig{
			{Label: "searxng", Driver: "searxng", Endpoint: "http://127.0.0.1:1/search"},
		}},
	})
	if err != nil {
		t.Fatalf("node.New: %v", err)
	}
	if !n.Scheduler().Handlers().IsIdempotent(watch.HandlerRef) {
		t.Fatal("agent:watch is not registered idempotent; it could never re-arm")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	releaseEgressOnCleanup(t)
	go func() { done <- n.Start(ctx) }()
	defer func() {
		cancel()
		<-done
	}()
	if err := n.Raft().WaitForLeader(t.Context(), 5*time.Second); err != nil {
		t.Fatalf("WaitForLeader: %v", err)
	}
	// Builtins are allowed by a seeded rule; a check before the seed lands is refused by policy.
	waitFor(t, func() bool {
		_, err := n.Raft().FSM().Store().Get(memory.BucketPolicyRules, "lobslaw-builtin-"+watch.ReportTool)
		return err == nil
	})
	memorytest.ActivateContracts(t, n.Raft(), 4)

	spec, err := watch.NewSpec(time.Hour, time.Time{}, 0, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	params := map[string]string{watch.ParamPrompt: "check the fare"}
	spec.SetParams(params)
	c := &lobslawv1.AgentCommitment{
		DueAt: timestamppb.New(time.Now().Add(-time.Second)), Reason: "the fare", HandlerRef: watch.HandlerRef,
		Owner: "user:alice", CreatedFor: "alice", Params: params,
		// A caller cannot pre-seed the state that decides whether the watch speaks.
		Watch: &lobslawv1.WatchState{Digest: "forged", Observation: state},
	}
	// The Plan API must refuse this unreachable watch before any checks run.
	if _, err := n.Plan().AddCommitment(ctx, &lobslawv1.AddCommitmentRequest{Commitment: c}); err == nil {
		t.Fatal("AddCommitment accepted an unreachable watch")
	}
	// Passing the creation check still leaves delivery failing, which the stored state below asserts.
	n.Plan().SetWatchReachable(func(context.Context, string, string, string) error { return nil })
	resp, err := n.Plan().AddCommitment(ctx, &lobslawv1.AddCommitmentRequest{Commitment: c})
	if err != nil {
		t.Fatalf("AddCommitment: %v", err)
	}

	got := &lobslawv1.AgentCommitment{}
	waitFor(t, func() bool {
		raw, err := n.Raft().FSM().Store().Get(memory.BucketCommitments, resp.Id)
		return err == nil && proto.Unmarshal(raw, got) == nil && got.GetWatch().GetLastChecked() != nil && got.ClaimedBy == ""
	})
	// The report arrived (a missing one fails differently), but this node cannot deliver, so it is not yet known.
	if !strings.Contains(got.Watch.LastFailure, "could not be delivered") || got.Watch.Digest != "" || got.Watch.Observation != "" {
		t.Errorf("stored state %+v; want the undelivered first report kept back, and no forged state", got.Watch)
	}
	if got.Status != "pending" || !got.DueAt.AsTime().After(time.Now().Add(30*time.Minute)) {
		t.Errorf("status %q due %v; want it re-armed for the next check", got.Status, got.DueAt.AsTime())
	}
	watches := 0
	_ = n.Raft().FSM().Store().ForEach(memory.BucketCommitments, func(_ string, raw []byte) error {
		var c lobslawv1.AgentCommitment
		if proto.Unmarshal(raw, &c) == nil && c.HandlerRef == watch.HandlerRef {
			watches++
		}
		return nil
	})
	if watches != 1 {
		t.Errorf("%d watches exist; the probe's watch_create was not refused", watches)
	}
	mu.Lock()
	defer mu.Unlock()
	slices.Sort(offered)
	want := watch.ProbeTools()
	slices.Sort(want)
	if got := slices.Compact(offered); !slices.Equal(got, want) {
		t.Errorf("the probe turn was offered %v; want exactly the allow-list %v", got, want)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in 15s")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
