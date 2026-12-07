package compute

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestApprovalPreservesTurnRounds(t *testing.T) {
	t.Parallel()
	for _, entry := range []string{"agent", "runner", "rpc"} {
		for _, reason := range []string{"spend", "tool_calls", "exposure", "chained"} {
			for _, rounds := range []int{1, 2} {
				t.Run(entry+"/"+reason+"/"+strconv.Itoa(rounds), func(t *testing.T) {
					t.Parallel()
					testApprovalTurnRounds(t, entry, reason, rounds, false)
				})
			}
		}
	}
}

func TestTaskApprovalPreservesTurnRounds(t *testing.T) {
	t.Parallel()
	testApprovalTurnRounds(t, "agent", "spend", 1, true)
}

func testApprovalTurnRounds(t *testing.T, entry, reason string, rounds int, task bool) {
	t.Helper()
	env := newAgentEnv(t)
	env.agent.cfg.MaxToolLoops = rounds
	env.agent.cfg.Registry = env.reg
	dispatcher := newTestDispatcher()
	executed := map[string]int{}
	for _, name := range []string{"generate_image", "lookup", "notify", "notify_again", "followup"} {
		risk := types.RiskReversible
		if strings.HasPrefix(name, "notify") {
			risk = types.RiskCommunicating
		}
		if err := env.reg.Register(&types.ToolDef{Name: name, Path: BuiltinScheme + name, RiskTier: risk, OutputUntrusted: new(false)}); err != nil {
			t.Fatal(err)
		}
		if err := dispatcher.Register(name, func(ctx context.Context, _ map[string]string) ([]byte, int, error) {
			executed[name]++
			if name == "generate_image" {
				CollectGeneration(ctx, "image", "model", ModalUsage{Unit: UnitImages, Quantity: 1}, types.ProviderPricing{UnitUSD: map[string]float64{"images": 1.25}}, time.Now(), nil)
			}
			return []byte("done"), 0, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	env.executor.SetBuiltins(dispatcher)
	tool := func(name string) ToolCall { return ToolCall{ID: name, Name: name, Arguments: `{}`} }
	batch, caps := roundsBatch(reason, tool)
	enabled, summaries := 0, 0
	provider := NewMockProviderFunc(func(req ChatRequest, _ int) (MockResponse, error) {
		if len(req.Tools) == 0 {
			summaries++
			// Even a provider ignoring the tool-free request cannot execute another tool.
			return MockResponse{Content: "summary", ToolCalls: []ToolCall{tool("followup")}}, nil
		}
		enabled++
		if enabled == 1 {
			return MockResponse{ToolCalls: batch}, nil
		}
		return MockResponse{ToolCalls: []ToolCall{tool("followup")}}, nil
	})
	env.agent.cfg.Provider = provider
	ctx := t.Context()
	if task {
		ctx = WithTaskExecution(ctx, turn.TaskScope{ID: "task", Owner: "user:alice", Actor: "user:alice", ClaimToken: "lease"}, func(context.Context, *pb.CheckGrantTaskApprovalRequest) (*pb.CheckGrantTaskApprovalResponse, error) {
			return &pb.CheckGrantTaskApprovalResponse{Granted: true}, nil
		})
	}
	req := turn.Request{Message: "generate", TurnID: "round-turn", Claims: &types.Claims{UserID: "alice"}, Caps: caps, UntrustedExposure: true,
		ConversationHistory: []Message{
			{Role: "user", Content: "older turn"},
			{Role: "assistant", ToolCalls: []ToolCall{{ID: "old_lookup", Name: "lookup", Arguments: `{}`}}},
			{Role: "tool", ToolCallID: "old_lookup", Content: "old result"},
		},
	}
	var runner turn.Runner = env.agent
	if entry == "rpc" {
		runner = &RemoteRunner{client: startTurnRPC(t, runner)}
	}
	var result *turn.Response
	var err error
	budget := mkBudget(t, caps)
	creq := ProcessMessageRequest{Message: req.Message, TurnID: req.TurnID, Claims: req.Claims, Budget: budget, UntrustedExposure: true, ConversationHistory: req.ConversationHistory}
	if entry == "agent" {
		var resp *ProcessMessageResponse
		resp, err = env.agent.RunToolCallLoop(ctx, creq)
		result = responseToTurn(resp)
	} else {
		result, err = runner.Run(ctx, req)
	}
	if err != nil || result == nil || !result.NeedsConfirmation {
		t.Fatalf("initial result = %+v, err = %v", result, err)
	}
	if !strings.Contains(result.ConfirmationReason, map[string]string{"spend": "budget exceeded on spend", "tool_calls": "budget exceeded on tool_calls", "exposure": exposedActionsReason, "chained": exposedActionsReason}[reason]) {
		t.Fatalf("unexpected reason: %q", result.ConfirmationReason)
	}
	result, approvals, err := approveUntilDone(ctx, entry, env.agent, runner, budget, creq, req, result)
	wantApprovals := 1
	if reason == "chained" {
		wantApprovals = 2
	}
	if approvals != wantApprovals {
		t.Errorf("approvals = %d, want %d", approvals, wantApprovals)
	}
	if task {
		if err == nil || !strings.Contains(err.Error(), "task reached the tool-loop limit") {
			t.Fatalf("task error = %v", err)
		}
	} else if err != nil || result == nil || result.Reply != "summary" || result.NeedsConfirmation {
		t.Fatalf("final result = %+v, err = %v", result, err)
	}
	wantSummary := 1
	if task {
		wantSummary = 0
	}
	if enabled != rounds || summaries != wantSummary {
		t.Errorf("tool-enabled rounds = %d, summaries = %d; want %d, %d", enabled, summaries, rounds, wantSummary)
	}
	for _, tc := range batch {
		if executed[tc.Name] != 1 {
			t.Errorf("%s executed %d times, want 1", tc.Name, executed[tc.Name])
		}
	}
	if executed["followup"] != rounds-1 {
		t.Errorf("followup executed %d times, want %d", executed["followup"], rounds-1)
	}
}

// roundsBatch returns the first-round batch and caps that raise the given confirmation reason.
func roundsBatch(reason string, tool func(string) ToolCall) ([]ToolCall, BudgetCaps) {
	switch reason {
	case "spend":
		return []ToolCall{tool("generate_image"), tool("lookup")}, BudgetCaps{MaxSpendUSD: .5}
	case "tool_calls":
		return []ToolCall{tool("generate_image"), tool("lookup")}, BudgetCaps{MaxToolCalls: 1}
	case "exposure":
		return []ToolCall{tool("notify"), tool("lookup")}, BudgetCaps{}
	case "chained":
		return []ToolCall{tool("notify"), tool("notify_again"), tool("lookup")}, BudgetCaps{}
	}
	return []ToolCall{tool("generate_image"), tool("lookup")}, BudgetCaps{}
}

// approveUntilDone approves each confirmation through the given entry point, at most three times.
func approveUntilDone(ctx context.Context, entry string, agent *Agent, runner turn.Runner, budget *TurnBudget, creq ProcessMessageRequest, req turn.Request, result *turn.Response) (*turn.Response, int, error) {
	approvals := 0
	var err error
	for result != nil && result.NeedsConfirmation && approvals < 3 {
		approvals++
		approved := WithTurnApproval(ctx, result.ConfirmationAction, result.ConfirmationResource)
		if entry == "agent" {
			budget.Relax()
			var resp *ProcessMessageResponse
			resp, err = agent.ResumeFromConfirmation(approved, creq, result.Messages)
			result = responseToTurn(resp)
		} else {
			req.Spent = result.BudgetState
			result, err = runner.Resume(approved, req, result.Messages)
		}
		if err != nil {
			break
		}
	}
	return result, approvals, err
}
