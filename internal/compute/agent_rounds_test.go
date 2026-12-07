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

func TestPendingToolCallTurnBoundary(t *testing.T) {
	t.Parallel()
	call := ToolCall{ID: "old", Name: "old_tool", Arguments: `{}`}
	assistant := Message{Role: "assistant", ToolCalls: []ToolCall{call}}
	pending := Message{Role: "tool", ToolCallID: call.ID, BudgetPending: true}
	user := Message{Role: "user", Content: "current turn"}
	for _, tt := range []struct {
		name     string
		messages []Message
		want     bool
	}{
		{"current_turn", []Message{user, assistant, pending}, true},
		{"earlier_turn", []Message{assistant, pending, user}, false},
		{"call_before_boundary", []Message{assistant, user, pending}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, index, found := pendingToolCall(tt.messages)
			if found != tt.want {
				t.Fatalf("found = %t, want %t", found, tt.want)
			}
			if found && (got != call || index != 2) {
				t.Fatalf("call = %+v, index = %d; want %+v at 2", got, index, call)
			}
		})
	}
}

func TestBudgetResumeDoesNotReplayEarlierTurn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ entry, message string }{{"agent", "current turn"}, {"runner", "current turn"}, {"agent", ""}, {"runner", ""}} {
		entry := tc.entry
		t.Run(entry+"/empty="+strconv.FormatBool(tc.message == ""), func(t *testing.T) {
			t.Parallel()
			env := newAgentEnv(t)
			if err := env.reg.Register(&types.ToolDef{Name: "old_tool", Path: BuiltinScheme + "old_tool", RiskTier: types.RiskReversible, OutputUntrusted: new(false)}); err != nil {
				t.Fatal(err)
			}
			executed := 0
			dispatcher := newTestDispatcher()
			if err := dispatcher.Register("old_tool", func(context.Context, map[string]string) ([]byte, int, error) {
				executed++
				t.Error("old_tool executed under another turn's budget approval")
				return []byte("old result"), 0, nil
			}); err != nil {
				t.Fatal(err)
			}
			env.executor.SetBuiltins(dispatcher)
			providerCalls := 0
			env.agent.cfg.Provider = deadlineProvider(func(ctx context.Context, _ ChatRequest) (*ChatResponse, error) {
				providerCalls++
				if providerCalls == 1 {
					CollectCost(ctx, CostRecord{ProviderLabel: "provider", CostUSD: 1})
				}
				return &ChatResponse{Content: "finished"}, nil
			})
			// An empty body (e.g. Slack after normalisation) must still open its own turn boundary.
			req := turn.Request{Message: tc.message, TurnID: "current", Claims: &types.Claims{UserID: "alice"}, Caps: BudgetCaps{MaxSpendUSD: .5},
				ConversationHistory: []Message{
					{Role: "user", Content: "earlier turn"},
					{Role: "assistant", ToolCalls: []ToolCall{{ID: "old", Name: "old_tool", Arguments: `{}`}}},
					{Role: "tool", ToolCallID: "old", BudgetPending: true},
				},
			}
			creq, err := requestFromTurn(req)
			if err != nil {
				t.Fatal(err)
			}
			paused, err := env.agent.RunToolCallLoop(t.Context(), creq)
			if err != nil || paused == nil || !paused.NeedsConfirmation || paused.ConfirmationReason != "budget exceeded on spend" {
				t.Fatalf("initial response = %+v, err = %v", paused, err)
			}
			if len(paused.ToolCalls) != 0 || paused.Messages[len(paused.Messages)-1].Role != "user" {
				t.Fatalf("expected spend pause before the current turn's assistant or tools: %+v", paused)
			}
			approved := WithTurnApproval(t.Context(), paused.ConfirmationAction, paused.ConfirmationResource)
			var result *turn.Response
			if entry == "agent" {
				creq.Budget.Relax()
				resp, resumeErr := env.agent.ResumeFromConfirmation(approved, creq, paused.Messages)
				result, err = responseToTurn(resp), resumeErr
			} else {
				req.Spent = paused.BudgetState
				var runner turn.Runner = env.agent
				result, err = runner.Resume(approved, req, paused.Messages)
			}
			if err != nil || result == nil || result.NeedsConfirmation || result.Reply != "finished" {
				t.Fatalf("resumed response = %+v, err = %v", result, err)
			}
			if executed != 0 || len(result.ToolCalls) != 0 || providerCalls != 2 {
				t.Fatalf("old_tool executions = %d, resumed tools = %+v, provider calls = %d", executed, result.ToolCalls, providerCalls)
			}
		})
	}
}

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

// Every fresh turn ends its seed on its own user message, even with an empty body and history.
func TestSeedAlwaysOpensTurn(t *testing.T) {
	t.Parallel()
	env := newAgentEnv(t)
	history := []Message{
		{Role: "user", Content: "earlier turn"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "old", Name: "old_tool", Arguments: `{}`}}},
		{Role: "tool", ToolCallID: "old", BudgetPending: true},
	}
	for _, history := range [][]Message{nil, history} {
		seeded := env.agent.seedMessages(ProcessMessageRequest{Message: "", ConversationHistory: history})
		if last := seeded[len(seeded)-1]; last.Role != "user" || last.Content == "" {
			t.Fatalf("history=%d: seed ends on %+v, want the turn's own user message", len(history), last)
		}
	}
}
