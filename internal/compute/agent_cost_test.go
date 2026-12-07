package compute

import (
	"context"
	"errors"
	"fmt"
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
			switch {
			case tt.llmFailure && !tt.exhausted:
				if !errors.Is(err, errGenerationCostLLM) {
					t.Fatalf("error = %v, want provider failure", err)
				}
			case err != nil:
				t.Fatal(err)
			case resp == nil:
				t.Fatal("missing turn response")
			}
			if tt.spendCap > 0 {
				want := 1
				if tt.overTools || tt.freshAfterResume {
					want++
				}
				if got := budget.State().ToolCalls; got != want {
					t.Errorf("tool calls = %d, want %d; admission must not reserve a slot", got, want)
				}
			}
			if got := budget.State().SpendUSD; got != 1.25 {
				t.Errorf("final spend = %v, want 1.25", got)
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
			if resp != nil {
				if resp.BudgetState != budget.State() {
					t.Errorf("reported budget = %+v, actual = %+v", resp.BudgetState, budget.State())
				}
				if resp.NeedsConfirmation != tt.wantsConfirmation() {
					t.Errorf("unexpected confirmation state: %+v", resp)
				}
				if limit := tt.budgetLimit(); limit != "" && resp.ConfirmationReason != "budget exceeded on "+limit {
					t.Errorf("unexpected budget confirmation: %+v", resp)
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
			}
			if got, want := provider.CallCount(), tt.wantLLMCalls(); got != want {
				t.Errorf("LLM calls = %d, want %d", got, want)
			}
		})
	}
}

func generationCostCases() []generationCostCase {
	cases := []generationCostCase{
		{name: "confirmation", confirmation: true},
		{name: "failed_llm", llmFailure: true},
		{name: "exhaustion", exhausted: true},
		{name: "failed_summary", exhausted: true, llmFailure: true},
		{name: "resumed", resumed: true, confirmation: true},
		{name: "normal"},
		{name: "spend_cap", spendCap: 0.5},
		{name: "spend_cap_at_exhaustion", spendCap: 0.5, exhausted: true},
		{name: "spend_cap_at_exhaustion_batch", spendCap: 0.5, exhausted: true, batch: true},
		{name: "tool_cap_at_exhaustion_batch", toolCap: 1, exhausted: true, batch: true},
		{name: "mixed_egress_run", entry: "runner", spendCap: 0.5, egressCap: 1, exhausted: true, batch: true},
		{name: "mixed_egress_resume", entry: "runner", spendCap: 0.5, egressCap: 1, exhausted: true, batch: true, resumed: true},
		{name: "mixed_egress_rpc_run", entry: "rpc", spendCap: 0.5, egressCap: 1, exhausted: true, batch: true},
		{name: "mixed_egress_rpc_resume", entry: "rpc", spendCap: 0.5, egressCap: 1, exhausted: true, batch: true, resumed: true},
		{name: "mixed_egress_final", spendCap: 0.5, egressCap: 1, exhausted: true, batch: true},
		{name: "parent_egress_final", spendCap: 0.5, egressCap: 1, parentNonSpend: true, parentSpend: true, exhausted: true, batch: true},
		{name: "parent_spend_child_egress_final", spendCap: 0.5, egressCap: 1, parentSpend: true, exhausted: true, batch: true},
		{name: "parent_spend_child_tools_final", spendCap: 0.5, toolCap: 1, parentSpend: true, exhausted: true, batch: true},
		{name: "mixed_egress_resumed", spendCap: 0.5, egressCap: 1, exhausted: true, batch: true, resumed: true},
		{name: "mixed_tools_resumed", spendCap: 0.5, toolCap: 1, parentSpend: true, exhausted: true, batch: true, resumed: true},
		{name: "mixed_egress_task", spendCap: 0.5, egressCap: 1, exhausted: true, batch: true, task: true},
		{name: "mixed_egress_resumed_task", spendCap: 0.5, egressCap: 1, exhausted: true, batch: true, resumed: true, task: true},
		{name: "spend_cap_before_next_tool", spendCap: 0.5, confirmation: true},
	}
	// Boundaries use dispatched calls, including a real prelude before tightening an overrun.
	for _, parent := range []bool{false, true} {
		for _, spend := range []float64{0, 0.5} {
			for _, spendParent := range []bool{false, true} {
				if spend == 0 && spendParent {
					continue
				}
				for _, boundary := range []struct {
					name      string
					tools     int
					egress    int64
					overTools bool
					limit     string
				}{
					{name: "tools_cap_minus_one", tools: 2},
					{name: "tools_at_cap", tools: 1, limit: "tool_calls"},
					{name: "tools_over_cap", tools: 1, overTools: true, limit: "tool_calls"},
					{name: "egress_below_cap", egress: 15},
					{name: "egress_at_cap", egress: 14},
					{name: "egress_over_cap", egress: 13, limit: "egress"},
					{name: "spend_only"},
				} {
					cases = append(cases, generationCostCase{
						name:      fmt.Sprintf("boundary/%s/parent_%t/spend_%g/spend_parent_%t", boundary.name, parent, spend, spendParent),
						exhausted: true, batch: true, boundary: true, spendCap: spend,
						toolCap: boundary.tools, egressCap: boundary.egress, overTools: boundary.overTools,
						parentSpend: spendParent, parentNonSpend: parent, expectedLimit: boundary.limit,
						allowLookup: spend == 0 && boundary.limit == "",
					})
				}
			}
		}
	}
	for _, entry := range []string{"", "runner", "rpc"} {
		for _, resumed := range []bool{false, true} {
			cases = append(cases, generationCostCase{
				name:  fmt.Sprintf("exact_tools/entry_%s/resumed_%t", entry, resumed),
				entry: entry, resumed: resumed, spendCap: 0.5, toolCap: 1, exhausted: true, batch: true,
			})
		}
	}
	for _, entry := range []string{"runner", "rpc"} {
		cases = append(cases, generationCostCase{
			name: "exact_tools_after_resume/" + entry, entry: entry,
			spendCap: 0.5, toolCap: 2, exhausted: true, batch: true, resumed: true, freshAfterResume: true,
		})
	}
	for _, resumed := range []bool{false, true} {
		cases = append(cases, generationCostCase{
			name: fmt.Sprintf("exact_tools/task/resumed_%t", resumed), task: true,
			resumed: resumed, spendCap: 0.5, toolCap: 1, exhausted: true, batch: true,
		})
	}
	cases = append(cases,
		generationCostCase{name: "exact_tools_nonfinal", spendCap: 0.5, toolCap: 1, batch: true},
		generationCostCase{name: "exact_tools_after_resume", spendCap: 0.5, toolCap: 2, exhausted: true, batch: true, resumed: true, freshAfterResume: true},
		generationCostCase{name: "exact_tools_after_resume/task", task: true, spendCap: 0.5, toolCap: 2, exhausted: true, batch: true, resumed: true, freshAfterResume: true},
	)
	return cases
}

var errGenerationCostLLM = errors.New("provider unavailable")

type generationCostCase struct {
	name             string
	entry            string
	confirmation     bool
	llmFailure       bool
	exhausted        bool
	resumed          bool
	batch            bool
	spendCap         float64
	toolCap          int
	egressCap        int64
	overTools        bool
	boundary         bool
	expectedLimit    string
	allowLookup      bool
	freshAfterResume bool
	parentSpend      bool
	parentNonSpend   bool
	task             bool
}

func (tt generationCostCase) budgetLimit() string {
	if tt.boundary {
		return tt.expectedLimit
	}
	switch {
	case tt.toolCap > 0:
		return "tool_calls"
	case tt.egressCap > 0:
		return "egress"
	case tt.spendCap > 0 && !tt.exhausted:
		return "spend"
	default:
		return ""
	}
}

// wantsConfirmation: only a spend stop lets an exhausted loop end with its summary; other caps still ask.
func (tt generationCostCase) wantsConfirmation() bool {
	if tt.boundary {
		return tt.expectedLimit != ""
	}
	return tt.confirmation || (tt.spendCap > 0 && !tt.exhausted) || tt.toolCap > 0 || tt.egressCap > 0
}

// wantLLMCalls is how many model calls the turn should make before it ends.
func (tt generationCostCase) wantLLMCalls() int {
	switch {
	case tt.resumed && !tt.freshAfterResume:
		if tt.wantsConfirmation() {
			return 0
		}
		return 1
	case tt.wantsConfirmation():
		return 1
	default:
		return 2
	}
}

// runGenerationCostTurn runs a turn whose first tool produces an image costing 1.25.
func runGenerationCostTurn(t *testing.T, tt generationCostCase) (*ProcessMessageResponse, *TurnBudget, *MockProvider, *int, error) {
	t.Helper()
	generate := ToolCall{ID: "image", Name: "generate_image", Arguments: `{}`}
	gated := ToolCall{ID: "write", Name: "notify", Arguments: `{}`}
	prelude := ToolCall{ID: "prelude", Name: "prelude", Arguments: `{}`}
	lookup := ToolCall{ID: "lookup", Name: "lookup", Arguments: `{}`}
	env := newAgentEnv(t)
	targetCaps := BudgetCaps{MaxSpendUSD: tt.spendCap, MaxToolCalls: tt.toolCap, MaxEgressBytes: tt.egressCap}
	budget, parent, caps := tt.newBudget(t, targetCaps)
	calls := []ToolCall{generate}
	if tt.overTools {
		calls = append([]ToolCall{prelude}, calls...)
	}
	if tt.confirmation {
		calls = append(calls, gated)
	}
	if tt.batch {
		calls = append(calls, lookup)
	}
	generated := new(int)
	dispatcher := newTestDispatcher()
	lookups := 0
	t.Cleanup(func() {
		want := 0
		if tt.allowLookup {
			want = 1
		}
		if lookups != want {
			t.Errorf("lookup executions = %d, want %d", lookups, want)
		}
	})
	for _, name := range []string{generate.Name, gated.Name, lookup.Name, prelude.Name} {
		risk := types.RiskReversible
		if name == gated.Name {
			risk = types.RiskCommunicating
		}
		if err := env.reg.Register(&types.ToolDef{Name: name, Path: BuiltinScheme + name, RiskTier: risk, OutputUntrusted: new(false)}); err != nil {
			t.Fatal(err)
		}
		if err := dispatcher.Register(name, func(ctx context.Context, _ map[string]string) ([]byte, int, error) {
			if name == prelude.Name && tt.entry != "" {
				BudgetFrom(ctx).Tighten(caps)
			}
			if name == lookup.Name && tt.allowLookup {
				lookups++
			}
			if name == prelude.Name || (name == lookup.Name && tt.allowLookup) {
				return nil, 0, nil
			}
			if name != generate.Name {
				t.Errorf("%s ran without approval or past the spend cap", name)
				return nil, 0, nil
			}
			*generated++
			budget = BudgetFrom(ctx)
			// Approval relaxes old caps; a new restriction must still gate the resumed suffix.
			if tt.entry != "" {
				budget.Tighten(caps)
			}
			if tt.overTools {
				if tt.parentNonSpend {
					parent.Tighten(BudgetCaps{MaxToolCalls: tt.toolCap})
				} else {
					budget.Tighten(BudgetCaps{MaxToolCalls: tt.toolCap})
				}
			}
			CollectArtifact(ctx, types.Attachment{Filename: "generated.png"})
			CollectGeneration(ctx, "image-provider", "image-model", ModalUsage{Unit: UnitImages, Quantity: 1}, types.ProviderPricing{UnitUSD: map[string]float64{"images": 1.25}}, time.Now(), nil)
			return []byte("image produced"), 0, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	env.executor.SetBuiltins(dispatcher)
	provider := NewMockProviderFunc(func(_ ChatRequest, index int) (MockResponse, error) {
		if index == 0 && (!tt.resumed || tt.freshAfterResume) {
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
	if tt.freshAfterResume {
		prior = []Message{{Role: "user", Content: req.Message}, {Role: "assistant", ToolCalls: []ToolCall{prelude}}, {Role: "tool", ToolCallID: prelude.ID, Content: "tool invocation requires confirmation"}}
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

func (tt generationCostCase) newBudget(t *testing.T, caps BudgetCaps) (*TurnBudget, *TurnBudget, BudgetCaps) {
	t.Helper()
	if tt.overTools {
		caps.MaxToolCalls++
	}
	var parentCaps BudgetCaps
	if tt.parentSpend {
		parentCaps.MaxSpendUSD, caps.MaxSpendUSD = caps.MaxSpendUSD, 0
	}
	if tt.parentNonSpend {
		parentCaps.MaxToolCalls, caps.MaxToolCalls = caps.MaxToolCalls, 0
		parentCaps.MaxEgressBytes, caps.MaxEgressBytes = caps.MaxEgressBytes, 0
	}
	budget := mkBudget(t, caps)
	var parent *TurnBudget
	if tt.parentSpend || tt.parentNonSpend || tt.boundary {
		var err error
		parent = mkBudget(t, parentCaps)
		budget, err = parent.Child(caps)
		if err != nil {
			t.Fatal(err)
		}
	}
	if parent != nil && tt.spendCap > 0 {
		t.Cleanup(func() {
			if got, want := parent.State().ToolCalls, budget.State().ToolCalls; got != want {
				t.Errorf("parent tool calls = %d, child = %d; admission must not reserve a slot", got, want)
			}
		})
	}
	return budget, parent, caps
}

// A restricted call is refused before it takes a tool slot, so a full allowance must not
// turn its final-round spend stop into a tool_calls confirmation; main ends the turn normally.
func TestSpendStopOnRestrictedCall(t *testing.T) {
	t.Parallel()
	for _, task := range []bool{false, true} {
		t.Run(fmt.Sprintf("task=%v", task), func(t *testing.T) {
			t.Parallel()
			generate := ToolCall{ID: "image", Name: "generate_image", Arguments: `{}`}
			restricted := ToolCall{ID: "restricted", Name: retiredConsoleCodeTool, Arguments: `{}`}
			ctx := t.Context()
			if task {
				restricted.Name = "task_create"
				ctx = WithTaskExecution(ctx, turn.TaskScope{ID: "task", Owner: "user:alice", Actor: "user:alice", ClaimToken: "lease"}, func(context.Context, *pb.CheckGrantTaskApprovalRequest) (*pb.CheckGrantTaskApprovalResponse, error) {
					return &pb.CheckGrantTaskApprovalResponse{Granted: true}, nil
				})
			}
			env := newAgentEnv(t)
			dispatcher := newTestDispatcher()
			if err := env.reg.Register(&types.ToolDef{Name: generate.Name, Path: BuiltinScheme + generate.Name, RiskTier: types.RiskReversible, OutputUntrusted: new(false)}); err != nil {
				t.Fatal(err)
			}
			if err := dispatcher.Register(generate.Name, func(ctx context.Context, _ map[string]string) ([]byte, int, error) {
				CollectArtifact(ctx, types.Attachment{Filename: "generated.png"})
				CollectGeneration(ctx, "image-provider", "image-model", ModalUsage{Unit: UnitImages, Quantity: 1}, types.ProviderPricing{UnitUSD: map[string]float64{"images": 1.25}}, time.Now(), nil)
				return []byte("image produced"), 0, nil
			}); err != nil {
				t.Fatal(err)
			}
			env.executor.SetBuiltins(dispatcher)
			provider := NewMockProviderFunc(func(_ ChatRequest, index int) (MockResponse, error) {
				if index == 0 {
					return MockResponse{ToolCalls: []ToolCall{generate, restricted}}, nil
				}
				return MockResponse{Content: "finished"}, nil
			})
			env.agent.cfg.Provider = provider
			env.agent.cfg.MaxToolLoops = 1
			budget := mkBudget(t, BudgetCaps{MaxSpendUSD: 0.5, MaxToolCalls: 1})
			resp, err := env.agent.RunToolCallLoop(ctx, ProcessMessageRequest{Message: "generate an image", Claims: &types.Claims{UserID: "alice"}, TurnID: "cost-turn", Budget: budget, UntrustedExposure: true})
			if resp == nil || resp.NeedsConfirmation {
				t.Fatalf("restricted call caused a confirmation: %+v, err=%v", resp, err)
			}
			wantCalls := 2
			if task {
				// Tasks end exhaustion with an error, not a summary.
				wantCalls = 1
				if err == nil || !strings.Contains(err.Error(), "tool-loop limit") {
					t.Fatalf("task error = %v, want tool-loop exhaustion", err)
				}
			} else if err != nil || resp.Reply != "finished" {
				t.Fatalf("reply = %q, err = %v; want the exhaustion summary", resp.Reply, err)
			}
			if got := provider.CallCount(); got != wantCalls {
				t.Errorf("LLM calls = %d, want %d", got, wantCalls)
			}
			if got := budget.State(); got.ToolCalls != 1 || got.SpendUSD != 1.25 {
				t.Errorf("budget = %+v, want one tool call and 1.25 spent", got)
			}
		})
	}
}
