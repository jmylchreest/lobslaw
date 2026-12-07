package compute

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestAgentGenerationCostOnExit(t *testing.T) {
	t.Parallel()
	for _, tt := range generationCostCases() {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			resp, budget, provider, generated, err := runGenerationCostTurn(t, tt)
			if tt.llmFailure && !tt.exhausted {
				if !errors.Is(err, errGenerationCostLLM) {
					t.Fatalf("error = %v, want provider failure", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if resp == nil {
				t.Fatal("missing turn response")
			}
			state := budget.State()
			if state.SpendUSD != 1.25 {
				t.Errorf("final spend = %v, want 1.25", state.SpendUSD)
			}
			if tt.spendCap > 0 && state.ToolCalls != 1 {
				t.Errorf("tool calls = %d, want 1; the spend cap must stop the next tool", state.ToolCalls)
			}
			var generationRecords int
			for _, rec := range budget.Records() {
				if rec.ProviderLabel == "image-provider" {
					generationRecords++
				}
			}
			if *generated != 1 || generationRecords != 1 {
				t.Errorf("generated %d images with %d cost records, want one each", *generated, generationRecords)
			}
			if resp.BudgetState != state {
				t.Errorf("reported budget = %+v, actual = %+v", resp.BudgetState, state)
			}
			if resp.NeedsConfirmation != (tt.wantReason != "") || resp.ConfirmationReason != tt.wantReason {
				t.Errorf("confirmation = %t, reason = %q; want reason %q", resp.NeedsConfirmation, resp.ConfirmationReason, tt.wantReason)
			}
			if len(resp.Attachments) != 1 || resp.Attachments[0].Filename != "generated.png" {
				t.Errorf("lost generated attachment: %+v", resp.Attachments)
			}
			if !resp.NeedsConfirmation && !tt.llmFailure && resp.Reply != "finished" {
				t.Errorf("reply = %q, want finished", resp.Reply)
			}
			if tt.exhausted && tt.llmFailure && !strings.Contains(resp.Reply, "tool-call limit") {
				t.Errorf("missing fallback reply: %q", resp.Reply)
			}
			if got := provider.CallCount(); got != tt.llmCalls {
				t.Errorf("LLM calls = %d, want %d", got, tt.llmCalls)
			}
		})
	}
}

func generationCostCases() []generationCostCase {
	return []generationCostCase{
		{name: "confirmation", nextTool: true, wantReason: exposedActionsReason, llmCalls: 1},
		{name: "failed_llm", llmFailure: true, task: true, llmCalls: 2},
		{name: "exhaustion", exhausted: true, llmCalls: 2},
		{name: "failed_summary", exhausted: true, llmFailure: true, llmCalls: 2},
		{name: "resumed", resumed: true, nextTool: true, wantReason: exposedActionsReason},
		{name: "normal", llmCalls: 2},
		{name: "spend_cap", spendCap: 0.5, wantReason: "budget exceeded on spend", llmCalls: 1},
		{name: "spend_cap_before_next_tool", spendCap: 0.5, nextTool: true, wantReason: "budget exceeded on spend", llmCalls: 1},
		{name: "spend_cap_resumed", resumed: true, spendCap: 0.5, nextTool: true, wantReason: "budget exceeded on spend"},
		{name: "spend_cap_at_exhaustion_batch", spendCap: 0.5, exhausted: true, nextTool: true, wantReason: "budget exceeded on spend", llmCalls: 1},
		{name: "runner", entry: "runner", llmCalls: 2},
		{name: "runner_resumed", entry: "runner", resumed: true, nextTool: true, wantReason: exposedActionsReason},
		{name: "rpc", entry: "rpc", llmCalls: 2},
		{name: "rpc_resumed", entry: "rpc", resumed: true, nextTool: true, wantReason: exposedActionsReason},
		{name: "task_context", task: true, llmCalls: 2},
	}
}

var errGenerationCostLLM = errors.New("provider unavailable")

type generationCostCase struct {
	name       string
	entry      string
	llmFailure bool
	exhausted  bool
	resumed    bool
	nextTool   bool
	spendCap   float64
	task       bool
	wantReason string
	llmCalls   int
}

// runGenerationCostTurn runs a turn whose first tool produces an image costing 1.25.
func runGenerationCostTurn(t *testing.T, tt generationCostCase) (*ProcessMessageResponse, *TurnBudget, *MockProvider, *int, error) {
	t.Helper()
	generate := ToolCall{ID: "image", Name: "generate_image", Arguments: `{}`}
	gated := ToolCall{ID: "write", Name: "notify", Arguments: `{}`}
	env := newAgentEnv(t)
	budget := mkBudget(t, BudgetCaps{MaxSpendUSD: tt.spendCap})
	calls := []ToolCall{generate}
	if tt.nextTool {
		calls = append(calls, gated)
	}
	generated := new(int)
	dispatcher := newTestDispatcher()
	for _, name := range []string{generate.Name, gated.Name} {
		risk := types.RiskReversible
		if name == gated.Name {
			risk = types.RiskCommunicating
		}
		if err := env.reg.Register(&types.ToolDef{Name: name, Path: BuiltinScheme + name, RiskTier: risk, OutputUntrusted: new(false)}); err != nil {
			t.Fatal(err)
		}
		if err := dispatcher.Register(name, func(ctx context.Context, _ map[string]string) ([]byte, int, error) {
			if name != generate.Name {
				t.Errorf("%s ran without approval or past the spend cap", name)
				return nil, 0, nil
			}
			*generated++
			budget = BudgetFrom(ctx)
			CollectArtifact(ctx, types.Attachment{Filename: "generated.png"})
			CollectGeneration(ctx, "image-provider", "image-model", ModalUsage{Unit: UnitImages, Quantity: 1}, types.ProviderPricing{UnitUSD: map[string]float64{"images": 1.25}}, time.Now(), nil)
			return []byte("image produced"), 0, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	env.executor.SetBuiltins(dispatcher)
	provider := NewMockProviderFunc(func(_ ChatRequest, index int) (MockResponse, error) {
		if index == 0 && !tt.resumed {
			return MockResponse{ToolCalls: calls}, nil
		}
		// A normal reply's final total alone would miss charges arriving one call late.
		if got := budget.State().SpendUSD; got != 1.25 {
			t.Errorf("spend before following LLM call = %v, want 1.25", got)
		}
		if tt.llmFailure {
			return MockResponse{}, errGenerationCostLLM
		}
		return MockResponse{Content: "finished"}, nil
	})
	env.agent.cfg.Provider = provider
	if tt.exhausted {
		env.agent.cfg.MaxToolLoops = 1
	}
	req := ProcessMessageRequest{Message: "generate an image", Claims: &types.Claims{UserID: "alice"}, TurnID: "cost-turn", Budget: budget, UntrustedExposure: true}
	prior := []Message{
		{Role: "user", Content: req.Message},
		{Role: "assistant", ToolCalls: calls},
		{Role: "tool", ToolCallID: generate.ID, Content: "tool invocation requires confirmation"},
	}
	resp, err := runGenerationCostEntry(t, tt, env.agent, req, prior)
	return resp, budget, provider, generated, err
}

func runGenerationCostEntry(t *testing.T, tt generationCostCase, agent *Agent, req ProcessMessageRequest, prior []Message) (*ProcessMessageResponse, error) {
	t.Helper()
	ctx := t.Context()
	if tt.task {
		ctx = WithTaskExecution(ctx, turn.TaskScope{ID: "task", Owner: "user:alice", Actor: "user:alice", ClaimToken: "lease"}, func(context.Context, *pb.CheckGrantTaskApprovalRequest) (*pb.CheckGrantTaskApprovalResponse, error) {
			return &pb.CheckGrantTaskApprovalResponse{Granted: true}, nil
		})
	}
	var resp *ProcessMessageResponse
	var err error
	switch {
	case tt.entry != "":
		var runner turn.Runner = agent
		if tt.entry == "rpc" {
			runner = &RemoteRunner{client: startTurnRPC(t, runner)}
		}
		input := turn.Request{Message: req.Message, Claims: req.Claims, TurnID: req.TurnID, Caps: req.Budget.Caps(), UntrustedExposure: true}
		var result *turn.Response
		if tt.resumed {
			result, err = runner.Resume(WithTurnApproval(ctx, "tool:exec", "generate_image"), input, prior)
		} else {
			result, err = runner.Run(ctx, input)
		}
		if result != nil {
			resp = &ProcessMessageResponse{Reply: result.Reply, NeedsConfirmation: result.NeedsConfirmation, ConfirmationReason: result.ConfirmationReason, BudgetState: result.BudgetState, Attachments: result.Attachments}
		}
	case tt.resumed:
		resp, err = agent.ResumeFromConfirmation(WithTurnApproval(ctx, "tool:exec", "generate_image"), req, prior)
	default:
		resp, err = agent.RunToolCallLoop(ctx, req)
	}
	return resp, err
}

// A cost collected by the exhaustion summary, after the loop's last drain, must reach the snapshot.
func TestSummaryCostReachesSnapshot(t *testing.T) {
	t.Parallel()
	env := newAgentEnv(t)
	if err := env.reg.Register(&types.ToolDef{Name: "lookup", Path: BuiltinScheme + "lookup", RiskTier: types.RiskReversible, OutputUntrusted: new(false)}); err != nil {
		t.Fatal(err)
	}
	dispatcher := newTestDispatcher()
	if err := dispatcher.Register("lookup", func(context.Context, map[string]string) ([]byte, int, error) { return []byte("ok"), 0, nil }); err != nil {
		t.Fatal(err)
	}
	env.executor.SetBuiltins(dispatcher)
	calls := 0
	env.agent.cfg.Provider = deadlineProvider(func(ctx context.Context, _ ChatRequest) (*ChatResponse, error) {
		calls++
		if calls == 1 {
			return &ChatResponse{ToolCalls: []ToolCall{{ID: "l", Name: "lookup", Arguments: `{}`}}}, nil
		}
		CollectCost(ctx, CostRecord{ProviderLabel: "summary-provider", CostUSD: 0.75})
		return &ChatResponse{Content: "summary"}, nil
	})
	env.agent.cfg.MaxToolLoops = 1
	budget := mkBudget(t, BudgetCaps{})
	resp, err := env.agent.RunToolCallLoop(t.Context(), ProcessMessageRequest{Message: "look", Claims: &types.Claims{UserID: "alice"}, TurnID: "summary-cost", Budget: budget})
	if err != nil || resp == nil {
		t.Fatalf("resp = %+v, err = %v", resp, err)
	}
	if got := budget.State().SpendUSD; got != 0.75 || resp.BudgetState != budget.State() {
		t.Fatalf("spend = %v, reported = %+v, actual = %+v; want 0.75 in both", got, resp.BudgetState, budget.State())
	}
}
