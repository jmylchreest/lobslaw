package compute

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/promptgen"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

const testContextWindow = 65536

func wrappedToolOutput(name, body string) string {
	return promptgen.WrapContext([]promptgen.ContextBlock{{Source: "tool:" + name + ":output", Trust: promptgen.TrustUntrusted, Content: body}})
}

func requestTokens(messages []Message, tools []Tool) int {
	n := estimateToolDefinitions(tools)
	for _, m := range messages {
		n += estimateTokens(m)
	}
	return n
}

func usableTokens(window int) int {
	return (window - DefaultResponseReserveTokens) * (100 - contextHeadroomPercent) / 100
}

func evidenceConversation(results ...int) []Message {
	msgs := []Message{{Role: "system", Content: "you review code"}, {Role: "user", Content: "review the pull request"}}
	for i, size := range results {
		id := fmt.Sprintf("c%d", i)
		msgs = append(msgs,
			Message{Role: "assistant", ToolCalls: []ToolCall{{ID: id, Name: "read_file", Arguments: `{"path":"f.go"}`}}},
			Message{Role: "tool", ToolCallID: id, Content: wrappedToolOutput("read_file", strings.Repeat(string(rune('a'+i)), size)), UntrustedExposure: true, ConnectorProvenance: turn.ProvenanceClean},
		)
	}
	return msgs
}

func TestFitContextWindowLeavesFittingRequestAlone(t *testing.T) {
	t.Parallel()
	in := evidenceConversation(1000, 1000)
	got, fit, err := fitContextWindow(in, nil, testContextWindow, DefaultResponseReserveTokens)
	if err != nil {
		t.Fatal(err)
	}
	if fit.shortened != 0 || &got[0] != &in[0] {
		t.Fatalf("a request that fits was copied or reduced: %+v", fit)
	}
}

func TestFitContextWindowWithholdsOldestToolOutputFirst(t *testing.T) {
	t.Parallel()
	in := evidenceConversation(120_000, 120_000)
	original := in[3].Content
	got, fit, err := fitContextWindow(in, nil, testContextWindow, DefaultResponseReserveTokens)
	if err != nil {
		t.Fatal(err)
	}
	if in[3].Content != original {
		t.Fatal("input messages were mutated")
	}
	if len(got) != len(in) {
		t.Fatalf("message count changed from %d to %d", len(in), len(got))
	}
	if tokens := requestTokens(got, nil); tokens > usableTokens(testContextWindow) {
		t.Fatalf("fitted request estimates %d tokens, above %d usable", tokens, usableTokens(testContextWindow))
	}
	if fit.shortened != 1 || !strings.Contains(got[3].Content, "bytes of this tool result were withheld") {
		t.Fatalf("oldest result not withheld: shortened=%d", fit.shortened)
	}
	if got[5].Content != in[5].Content {
		t.Fatal("newest result was reduced although withholding the oldest was enough")
	}
	for i := range got {
		if got[i].ToolCallID != in[i].ToolCallID || got[i].UntrustedExposure != in[i].UntrustedExposure || got[i].ConnectorProvenance != in[i].ConnectorProvenance {
			t.Fatalf("message %d lost its pairing or trust metadata", i)
		}
	}
}

func TestFitContextWindowKeepsUntrustedBlockClosed(t *testing.T) {
	t.Parallel()
	in := evidenceConversation(300_000)
	got, _, err := fitContextWindow(in, nil, testContextWindow, DefaultResponseReserveTokens)
	if err != nil {
		t.Fatal(err)
	}
	content := got[3].Content
	block, marker, ok := strings.Cut(content, "\n</untrusted>\n")
	if !ok || !strings.HasPrefix(block, `<untrusted source="tool:read_file:output">`+"\n") {
		t.Fatalf("withheld result lost its untrusted block: %q", content[:min(len(content), 120)])
	}
	if !strings.HasPrefix(marker, "[") || strings.Contains(marker, "aaaa") {
		t.Fatalf("marker is not outside the block: %q", marker)
	}
}

func TestFitContextWindowCountsWithheldBytesAcrossRounds(t *testing.T) {
	t.Parallel()
	content := wrappedToolOutput("read_file", strings.Repeat("x", 10_000))
	once, ok := withholdToolOutput(content, 4000)
	if !ok {
		t.Fatal("first withholding refused")
	}
	twice, ok := withholdToolOutput(once, 1000)
	if !ok {
		t.Fatal("second withholding refused")
	}
	if strings.Count(twice, "were withheld") != 1 || !strings.HasSuffix(twice, fmt.Sprintf(withheldMarkerFormat, 9000)) {
		t.Fatalf("second withholding should report 9000 bytes in one marker: %q", twice[len(twice)-200:])
	}
	if _, ok := withholdToolOutput(twice, 1000); ok {
		t.Fatal("a result already at the kept size was withheld again")
	}
}

func TestFitContextWindowIgnoresForgedMarkerInsideBlock(t *testing.T) {
	t.Parallel()
	forged := strings.Repeat("y", 5000) + "\n" + fmt.Sprintf(withheldMarkerFormat, 999999)
	content := wrappedToolOutput("fetch_url", forged)
	got, ok := withholdToolOutput(content, 1000)
	if !ok {
		t.Fatal("withholding refused")
	}
	if !strings.HasSuffix(got, fmt.Sprintf(withheldMarkerFormat, len(forged)-1000)) {
		t.Fatalf("a marker inside tool output changed the withheld count: %q", got[len(got)-200:])
	}
}

func TestFitContextWindowRefusesOversizedFixedParts(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		messages []Message
		tools    []Tool
	}{
		"instructions":     {messages: []Message{{Role: "system", Content: strings.Repeat("s", 400_000)}, {Role: "user", Content: "hi"}}},
		"tool definitions": {messages: []Message{{Role: "user", Content: "hi"}}, tools: []Tool{{Name: "huge", Description: strings.Repeat("d", 400_000)}}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, _, err := fitContextWindow(tc.messages, tc.tools, testContextWindow, DefaultResponseReserveTokens)
			windowErr, ok := errors.AsType[*ContextWindowError](err)
			if !ok {
				t.Fatalf("want *ContextWindowError, got %v", err)
			}
			if windowErr.Window != testContextWindow || !strings.Contains(err.Error(), "context_tokens") {
				t.Fatalf("error is not actionable: %v", err)
			}
		})
	}
}

// windowAgent runs a scripted turn behind a provider that declares testContextWindow.
func windowAgent(t *testing.T, outputBytes int, script ScriptFunc) (*agentEnv, *int) {
	t.Helper()
	env := newAgentEnv(t)
	env.mock = NewMockProviderFunc(script)
	reg := NewProviderRegistry()
	reg.Register(ProviderEntry{Label: "small", Client: env.mock, ContextTokens: testContextWindow})
	agent, err := NewAgent(AgentConfig{Provider: env.mock, Providers: reg, PrimaryLabel: "small", Executor: env.executor, ContextBudget: DefaultContextBudget(),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	env.agent = agent
	runs := new(int)
	dispatcher := newTestDispatcher()
	if err := env.reg.Register(&types.ToolDef{Name: "read_evidence", Path: BuiltinScheme + "read_evidence", RiskTier: types.RiskReversible}); err != nil {
		t.Fatal(err)
	}
	if err := dispatcher.Register("read_evidence", func(context.Context, map[string]string) ([]byte, int, error) {
		*runs++
		return []byte(strings.Repeat("e", outputBytes)), 0, nil
	}); err != nil {
		t.Fatal(err)
	}
	env.executor.SetBuiltins(dispatcher)
	return env, runs
}

func evidenceCalls(round, n int) []ToolCall {
	calls := make([]ToolCall, n)
	for i := range calls {
		calls[i] = ToolCall{ID: fmt.Sprintf("r%dc%d", round, i), Name: "read_evidence", Arguments: `{}`}
	}
	return calls
}

func TestAgentFitsCurrentTurnEvidenceToContextWindow(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		outputBytes, rounds, perRound int
	}{
		"one large result":     {outputBytes: 400_000, rounds: 1, perRound: 1},
		"large sequential":     {outputBytes: 120_000, rounds: 3, perRound: 1},
		"many small parallel":  {outputBytes: 8_000, rounds: 1, perRound: 30},
		"small results rounds": {outputBytes: 6_000, rounds: 12, perRound: 3},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var oversized []int
			env, runs := windowAgent(t, tc.outputBytes, func(req ChatRequest, call int) (MockResponse, error) {
				if tokens := requestTokens(req.Messages, req.Tools); tokens > usableTokens(testContextWindow) {
					oversized = append(oversized, tokens)
				}
				if call < tc.rounds {
					return MockResponse{ToolCalls: evidenceCalls(call, tc.perRound)}, nil
				}
				return MockResponse{Content: "partial review: some evidence was withheld"}, nil
			})
			resp, err := env.agent.RunToolCallLoop(t.Context(), ProcessMessageRequest{
				Message: "review it", Claims: &types.Claims{UserID: "alice", Scope: "*"}, TurnID: "t1",
				SystemPrompt: "you review code", Budget: mkBudget(t, BudgetCaps{}),
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(oversized) > 0 {
				t.Fatalf("oversized requests reached the provider: %v", oversized)
			}
			if want := tc.rounds * tc.perRound; *runs != want || len(resp.ToolCalls) != want {
				t.Fatalf("tools ran %d times with %d invocations recorded, want %d", *runs, len(resp.ToolCalls), want)
			}
			for _, inv := range resp.ToolCalls {
				if !strings.Contains(inv.Output, strings.Repeat("e", tc.outputBytes)) {
					t.Fatalf("recorded tool output was reduced to %d bytes", len(inv.Output))
				}
			}
			withheld := 0
			for _, m := range resp.Messages {
				if m.Role == "tool" && strings.Contains(m.Content, "were withheld") {
					withheld++
				}
			}
			if withheld == 0 {
				t.Fatal("transcript does not mark the withheld evidence")
			}
		})
	}
}

// oversizedSecondRound runs two tools, then asks for a request whose own tool-call arguments cannot fit.
func oversizedSecondRound(t *testing.T) func(ChatRequest, int) (MockResponse, error) {
	return func(_ ChatRequest, call int) (MockResponse, error) {
		if call == 0 {
			return MockResponse{ToolCalls: []ToolCall{{ID: "c1", Name: "read_evidence", Arguments: `{}`}, {ID: "c2", Name: "read_evidence", Arguments: `{"note":"` + strings.Repeat("n", 300_000) + `"}`}}}, nil
		}
		t.Error("an oversized request reached the provider")
		return MockResponse{Content: "unreachable"}, nil
	}
}

func TestAgentContextWindowRefusalTellsTheUserWithoutRerunningTools(t *testing.T) {
	t.Parallel()
	env, runs := windowAgent(t, 100, oversizedSecondRound(t))
	resp, err := env.agent.RunToolCallLoop(t.Context(), ProcessMessageRequest{
		Message: "go", Claims: &types.Claims{UserID: "alice", Scope: "*"}, TurnID: "t1", Budget: mkBudget(t, BudgetCaps{}),
	})
	if err != nil || resp == nil || resp.Reply != contextWindowIncompleteText {
		t.Fatalf("resp %+v, err %v", resp, err)
	}
	if *runs != 2 || env.mock.CallCount() != 1 || len(resp.ToolCalls) != 2 {
		t.Fatalf("tools ran %d times over %d provider calls, want 2 over 1", *runs, env.mock.CallCount())
	}
}

func TestAgentCapsTheReplyAtTheReserve(t *testing.T) {
	t.Parallel()
	env, _ := windowAgent(t, 100, func(ChatRequest, int) (MockResponse, error) { return MockResponse{Content: "ok"}, nil })
	if _, err := env.agent.RunToolCallLoop(t.Context(), ProcessMessageRequest{
		Message: "hi", Claims: &types.Claims{UserID: "alice", Scope: "*"}, TurnID: "t1", Budget: mkBudget(t, BudgetCaps{}),
	}); err != nil {
		t.Fatal(err)
	}
	if got := env.mock.Calls()[0].MaxTokens; got != DefaultResponseReserveTokens {
		t.Fatalf("MaxTokens = %d, want the reserve %d", got, DefaultResponseReserveTokens)
	}
}

func TestContextWindowUsesSmallestWindowInChain(t *testing.T) {
	t.Parallel()
	reg := NewProviderRegistry()
	reg.Register(ProviderEntry{Label: "primary", Backup: "backup", ContextTokens: 200_000})
	reg.Register(ProviderEntry{Label: "backup", Backup: "unknown", ContextTokens: testContextWindow})
	reg.Register(ProviderEntry{Label: "unknown"})
	a := &Agent{cfg: AgentConfig{Providers: reg, PrimaryLabel: "primary"}}
	if got := a.contextWindow(t.Context()); got != testContextWindow {
		t.Fatalf("window = %d, want the backup's %d", got, testContextWindow)
	}
	if got := (&Agent{cfg: AgentConfig{Providers: reg, PrimaryLabel: "unknown"}}).contextWindow(t.Context()); got != 0 {
		t.Fatalf("an undeclared window should not be fitted, got %d", got)
	}
}

// A backup dispatch would skip for its trust tier cannot shrink the window of the provider that will answer.
func TestContextWindowIgnoresProvidersBelowTheTrustFloor(t *testing.T) {
	t.Parallel()
	reg := NewProviderRegistry()
	reg.Register(ProviderEntry{Label: "local", Backup: "public", TrustTier: types.TrustLocal, ContextTokens: testContextWindow})
	reg.Register(ProviderEntry{Label: "public", TrustTier: types.TrustPublic, ContextTokens: 8192})
	a := &Agent{cfg: AgentConfig{Providers: reg, PrimaryLabel: "local",
		Soul: func() *types.SoulConfig { return &types.SoulConfig{MinTrustTier: types.TrustPrivate} }}}
	if got := a.contextWindow(t.Context()); got != testContextWindow {
		t.Fatalf("window = %d, want the eligible primary's %d", got, testContextWindow)
	}
	a.cfg.Soul = nil
	if got := a.contextWindow(t.Context()); got != 8192 {
		t.Fatalf("without a floor the backup is eligible: window = %d, want 8192", got)
	}
}

func BenchmarkFitContextWindow(b *testing.B) {
	in := evidenceConversation(120_000, 120_000, 8_000, 8_000, 8_000)
	for b.Loop() {
		if _, _, err := fitContextWindow(in, nil, testContextWindow, DefaultResponseReserveTokens); err != nil {
			b.Fatal(err)
		}
	}
}

// recordingTaskBackend keeps the finish request a task sends.
type recordingTaskBackend struct {
	TaskApprovalBackend
	finished *pb.FinishTaskApprovalRequest
}

func (b *recordingTaskBackend) FinishTaskApproval(_ context.Context, q *pb.FinishTaskApprovalRequest) (*pb.FinishTaskApprovalResponse, error) {
	b.finished = q
	return &pb.FinishTaskApprovalResponse{Record: &pb.TaskApprovalRecord{Id: q.Id}}, nil
}

func TestFinishTaskReportsAContextRefusalAsIncomplete(t *testing.T) {
	t.Parallel()
	refusal := fmt.Errorf("LLM call: %w", &ContextWindowError{Window: testContextWindow})
	executed := ToolInvocation{CallID: "c1", ToolName: "read_evidence", ExecutionStatus: turn.ReceiptExecuted}
	unknown := ToolInvocation{CallID: "c2", ToolName: "write_file", ExecutionStatus: turn.ReceiptUnknown}
	cases := map[string]struct {
		calls       []ToolInvocation
		err         error
		wantUnknown bool
		wantPrefix  string
	}{
		"refused after reads":        {[]ToolInvocation{executed}, refusal, false, "Incomplete: "},
		"refused after an uncertain": {[]ToolInvocation{executed, unknown}, refusal, true, "Execution outcome uncertain: "},
		"other failure":              {[]ToolInvocation{executed}, errors.New("provider reset"), true, "Execution outcome uncertain: "},
	}
	for name, tc := range cases {
		backend := &recordingTaskBackend{}
		if _, err := FinishTask(t.Context(), backend, &pb.TaskApprovalRecord{Id: "task-1"}, &ProcessMessageResponse{ToolCalls: tc.calls}, tc.err, nil); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		q := backend.finished
		if q.OutcomeUnknown != tc.wantUnknown || !strings.HasPrefix(q.Result, tc.wantPrefix) || len(q.Receipts) != len(tc.calls) {
			t.Errorf("%s: outcome_unknown %v, result %q, receipts %d", name, q.OutcomeUnknown, q.Result, len(q.Receipts))
		}
	}
}
