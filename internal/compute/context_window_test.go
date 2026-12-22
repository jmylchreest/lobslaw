package compute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/github"
	"github.com/jmylchreest/lobslaw/internal/github/readiness"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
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

// newWindowAgent runs scripted turns behind a provider with a declared window.
func newWindowAgent(t *testing.T, window int, script ScriptFunc) *agentEnv {
	t.Helper()
	env := newAgentEnv(t)
	env.mock = NewMockProviderFunc(script)
	reg := NewProviderRegistry()
	reg.Register(ProviderEntry{Label: "small", Client: env.mock, ContextTokens: window})
	agent, err := NewAgent(AgentConfig{Provider: env.mock, Providers: reg, PrimaryLabel: "small", Executor: env.executor, ContextBudget: DefaultContextBudget(),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	env.agent = agent
	return env
}

func windowAgent(t *testing.T, window, outputBytes int, script ScriptFunc) (*agentEnv, *int) {
	t.Helper()
	env := newWindowAgent(t, window, script)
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

func TestAgentTrimsUncoveredReplayAsLiveEvidenceGrows(t *testing.T) {
	t.Parallel()
	var history []Message
	for i := range 30 {
		id := fmt.Sprint(i)
		history = append(history,
			Message{Seq: uint64(i*2 + 1), TurnID: id, Role: "user", Content: strings.Repeat("Routine status? ", 70)},
			Message{Seq: uint64(i*2 + 2), TurnID: id, Role: "assistant", Content: strings.Repeat("Routine checks passed. ", 70)},
		)
	}
	const toolCount = 8
	env, runs := windowAgent(t, 16_384, 10_000, func(_ ChatRequest, call int) (MockResponse, error) {
		if call == 0 {
			return MockResponse{ToolCalls: evidenceCalls(0, toolCount)}, nil
		}
		return MockResponse{Content: "The checks passed."}, nil
	})
	req := ProcessMessageRequest{
		Message: "Check again.", SystemPrompt: "Answer the user.", ConversationHistory: history,
		Claims: &types.Claims{UserID: "test-user", Scope: "*"}, Budget: mkBudget(t, BudgetCaps{}),
	}
	resp, err := env.agent.RunToolCallLoop(t.Context(), req)
	calls := env.mock.Calls()
	if err != nil || resp.Reply != "The checks passed." || len(calls) != 2 || *runs != toolCount {
		t.Fatalf("expected one tool round and an answer: %v, %v, calls=%d, tools=%d", resp, err, len(calls), *runs)
	}
	first, second := calls[0].Messages[1], calls[1].Messages[1]
	if second.Seq <= first.Seq || second.Role != "user" {
		t.Fatalf("tool round did not make room by dropping whole exchanges: first seq=%d, second seq=%d (%s)", first.Seq, second.Seq, second.Role)
	}
	live := resp.Messages[resp.TurnStartIndex:]
	if len(live) != toolCount+3 || live[0].Content != "Check again." || len(live[1].ToolCalls) != toolCount {
		t.Fatalf("turn boundary or tool round lost: %+v", live)
	}

	// Simulate an approval resume whose saved replay has yet to be trimmed
	// for the tool results. Only the new answer should be appended.
	prior := slices.Concat(calls[0].Messages, live[1:len(live)-1])
	resumed, err := env.agent.ResumeFromConfirmation(t.Context(), req, prior)
	if err != nil || resumed.Reply != "The checks passed." || len(env.mock.Calls()) != 3 || *runs != toolCount {
		t.Fatalf("resume failed: %v, %v, calls=%d, tools=%d", resumed, err, len(env.mock.Calls()), *runs)
	}
	if got := resumed.Messages[resumed.TurnStartIndex:]; len(got) != 1 || got[0].Role != "assistant" {
		t.Fatalf("resume appended saved messages: %+v", got)
	}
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
			env, runs := windowAgent(t, testContextWindow, tc.outputBytes, func(req ChatRequest, call int) (MockResponse, error) {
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
			calls := env.mock.Calls()
			last := calls[len(calls)-1]
			wantUsage := turn.ContextUsage{ReserveTokens: DefaultResponseReserveTokens, WindowTokens: testContextWindow, PromptTokens: requestTokens(last.Messages, last.Tools), Approximate: true, ToolOutputWithheld: true}
			if resp.ContextUsage == nil || *resp.ContextUsage != wantUsage {
				t.Fatalf("reply context = %+v, want %+v", resp.ContextUsage, wantUsage)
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
	env, runs := windowAgent(t, testContextWindow, 100, oversizedSecondRound(t))
	resp, err := env.agent.RunToolCallLoop(t.Context(), ProcessMessageRequest{
		Message: "go", Claims: &types.Claims{UserID: "alice", Scope: "*"}, TurnID: "t1", Budget: mkBudget(t, BudgetCaps{}),
	})
	if err != nil || resp == nil || resp.Reply != contextWindowIncompleteText {
		t.Fatalf("resp %+v, err %v", resp, err)
	}
	if resp.ContextUsage == nil || resp.ContextUsage.Overflow == nil || resp.ContextUsage.Overflow.LiveEvidence == 0 {
		t.Fatal("refused turn did not carry its context breakdown")
	}
	if *runs != 2 || env.mock.CallCount() != 1 || len(resp.ToolCalls) != 2 {
		t.Fatalf("tools ran %d times over %d provider calls, want 2 over 1", *runs, env.mock.CallCount())
	}
}

func TestAgentCapsTheReplyAtTheReserve(t *testing.T) {
	t.Parallel()
	env, _ := windowAgent(t, testContextWindow, 100, func(ChatRequest, int) (MockResponse, error) { return MockResponse{Content: "ok"}, nil })
	if _, err := env.agent.RunToolCallLoop(t.Context(), ProcessMessageRequest{
		Message: "hi", Claims: &types.Claims{UserID: "alice", Scope: "*"}, TurnID: "t1", Budget: mkBudget(t, BudgetCaps{}),
	}); err != nil {
		t.Fatal(err)
	}
	if got := env.mock.Calls()[0].MaxTokens; got != DefaultResponseReserveTokens {
		t.Fatalf("MaxTokens = %d, want the reserve %d", got, DefaultResponseReserveTokens)
	}
}

// windowProvider records the requests it receives and fails with err.
type windowProvider struct {
	mu   sync.Mutex
	err  error
	reqs []ChatRequest
}

func (p *windowProvider) Chat(_ context.Context, req ChatRequest) (*ChatResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reqs = append(p.reqs, req)
	if p.err != nil {
		return nil, p.err
	}
	return &ChatResponse{Content: "ok", FinishReason: "stop"}, nil
}

func windowChainAgent(primary, backup ProviderEntry, floor types.TrustTier) *Agent {
	reg := NewProviderRegistry()
	primary.Backup = backup.Label
	reg.Register(primary)
	reg.Register(backup)
	return &Agent{cfg: AgentConfig{Providers: reg, PrimaryLabel: primary.Label, ContextBudget: DefaultContextBudget(),
		Soul:   func() *types.SoulConfig { return &types.SoulConfig{MinTrustTier: floor} },
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}}
}

// A failover refits the request to the backup it actually calls, so a smaller backup never gets what only the primary could take.
func TestDispatchFitsEachAttemptToItsOwnWindow(t *testing.T) {
	t.Parallel()
	primary := &windowProvider{err: Transient(errors.New("rate limited"))}
	backup := &windowProvider{}
	a := windowChainAgent(
		ProviderEntry{Label: "big", TrustTier: types.TrustLocal, ContextTokens: 200_000, Client: primary},
		ProviderEntry{Label: "small", TrustTier: types.TrustLocal, ContextTokens: testContextWindow, Client: backup},
		types.TrustPublic)
	msgs := evidenceConversation(120_000, 120_000)
	res, err := a.callLLM(t.Context(), ProcessMessageRequest{}, msgs)
	if err != nil {
		t.Fatal(err)
	}
	if got := requestTokens(primary.reqs[0].Messages, nil); got != requestTokens(msgs, nil) {
		t.Fatalf("the primary's request was reduced to %d tokens although it fitted", got)
	}
	sent := backup.reqs[0]
	if got := requestTokens(sent.Messages, nil); got > usableTokens(testContextWindow) || sent.MaxTokens != DefaultResponseReserveTokens {
		t.Fatalf("backup got %d tokens with MaxTokens %d", got, sent.MaxTokens)
	}
	if res.cost.ProviderLabel != "small" || requestTokens(res.sent, nil) != requestTokens(sent.Messages, nil) {
		t.Fatal("the transcript does not record what the answering provider was sent")
	}
	want := turn.ContextUsage{ReserveTokens: DefaultResponseReserveTokens, WindowTokens: testContextWindow, PromptTokens: requestTokens(sent.Messages, nil), Approximate: true, ToolOutputWithheld: true}
	if res.contextUsage == nil || *res.contextUsage != want {
		t.Fatalf("reply context = %+v, want %+v", res.contextUsage, want)
	}
}

func TestReplyContextUsageWithReportedTokens(t *testing.T) {
	t.Parallel()
	for _, window := range []int{0, testContextWindow} {
		env := newWindowAgent(t, window, func(ChatRequest, int) (MockResponse, error) {
			return MockResponse{Content: "ok", Usage: Usage{PromptTokens: 123}}, nil
		})
		resp, err := env.agent.Run(t.Context(), turn.Request{Message: "hi", Claims: &types.Claims{UserID: "alice"}})
		if err != nil {
			t.Fatal(err)
		}
		if window == 0 {
			if resp.ContextUsage != nil {
				t.Fatalf("unknown window supplied context usage: %+v", resp.ContextUsage)
			}
			continue
		}
		want := turn.ContextUsage{ReserveTokens: DefaultResponseReserveTokens, WindowTokens: window, PromptTokens: 123}
		if resp.ContextUsage == nil || *resp.ContextUsage != want {
			t.Fatalf("reply context = %+v, want %+v", resp.ContextUsage, want)
		}
	}
}

func TestReplyContextUsageIncludesPreviouslyWithheldToolOutput(t *testing.T) {
	t.Parallel()
	messages := evidenceConversation(10_000)
	messages[3].Content, _ = withholdToolOutput(messages[3].Content, 1000)
	_, fit, err := fitContextWindow(messages, nil, testContextWindow, DefaultResponseReserveTokens)
	if err != nil || fit.shortened != 0 {
		t.Fatalf("request should fit without further withholding: %+v, %v", fit, err)
	}
	if usage := fit.usage(123, messages); !usage.ToolOutputWithheld {
		t.Fatal("reply context missed a carried-forward withheld result")
	}
}

// A backup below the trust floor is never fitted or called, so it cannot refuse or shrink the primary's request.
func TestDispatchIgnoresBackupsBelowTheTrustFloor(t *testing.T) {
	t.Parallel()
	primary := &windowProvider{}
	backup := &windowProvider{}
	a := windowChainAgent(
		ProviderEntry{Label: "local", TrustTier: types.TrustLocal, ContextTokens: testContextWindow, Client: primary},
		ProviderEntry{Label: "public", TrustTier: types.TrustPublic, ContextTokens: 8192, Client: backup},
		types.TrustPrivate)
	msgs := evidenceConversation(20_000)
	if _, err := a.dispatchWithBackup(t.Context(), ChatRequest{Messages: msgs}); err != nil {
		t.Fatal(err)
	}
	if len(primary.reqs) != 1 || requestTokens(primary.reqs[0].Messages, nil) != requestTokens(msgs, nil) || len(backup.reqs) != 0 {
		t.Fatalf("primary calls %d, backup calls %d", len(primary.reqs), len(backup.reqs))
	}
}

// When no eligible provider can take the request, nothing is sent and the refusal is the error.
func TestDispatchReportsARequestNoProviderCanTake(t *testing.T) {
	t.Parallel()
	primary := &windowProvider{}
	backup := &windowProvider{}
	a := windowChainAgent(
		ProviderEntry{Label: "a", TrustTier: types.TrustLocal, ContextTokens: testContextWindow, Client: primary},
		ProviderEntry{Label: "b", TrustTier: types.TrustLocal, ContextTokens: 8192, Client: backup},
		types.TrustPublic)
	_, err := a.dispatchWithBackup(t.Context(), ChatRequest{Messages: []Message{{Role: "system", Content: strings.Repeat("s", 400_000)}}})
	if _, ok := errors.AsType[*ContextWindowError](err); !ok || len(primary.reqs)+len(backup.reqs) != 0 {
		t.Fatalf("err %v, calls %d", err, len(primary.reqs)+len(backup.reqs))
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
		"refused after reads":         {[]ToolInvocation{executed}, refusal, false, "Incomplete: "},
		"refused after an uncertain":  {[]ToolInvocation{executed, unknown}, refusal, true, "Execution outcome uncertain: "},
		"other failure":               {[]ToolInvocation{executed}, errors.New("provider reset"), true, "Execution outcome uncertain: "},
		"refused after a resumed leg": {nil, refusal, true, "Execution outcome uncertain: "},
	}
	for name, tc := range cases {
		backend := &recordingTaskBackend{}
		task := &pb.TaskApprovalRecord{Id: "task-1"}
		if name == "refused after a resumed leg" {
			// An earlier leg's unknown outcome is kept on the claimed record, not in this leg's calls.
			task.Receipts = []*pb.TurnToolInvocation{{CallId: "c0", ToolName: "write_file", ExecutionStatus: turn.ReceiptUnknown}}
		}
		if _, err := FinishTask(t.Context(), backend, task, &ProcessMessageResponse{ToolCalls: tc.calls}, tc.err, nil); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		q := backend.finished
		if q.OutcomeUnknown != tc.wantUnknown || !strings.HasPrefix(q.Result, tc.wantPrefix) || len(q.Receipts) != len(tc.calls) {
			t.Errorf("%s: outcome_unknown %v, result %q, receipts %d", name, q.OutcomeUnknown, q.Result, len(q.Receipts))
		}
	}
}

// hasToolResult reports whether messages carry the tool result for id with text in it.
func hasToolResult(messages []Message, id, text string) bool {
	return slices.ContainsFunc(messages, func(m Message) bool {
		return m.Role == "tool" && m.ToolCallID == id && strings.Contains(m.Content, text)
	})
}

// extendBudgetAndResume pauses task, approves one more tool call and resumes it
// through a fresh adapter, using only the committed checkpoint.
func extendBudgetAndResume(t *testing.T, log *taskTestLog, store *memory.Store, agent *Agent, task *pb.TaskApprovalRecord, req ProcessMessageRequest, resp *ProcessMessageResponse) (*pb.TaskApprovalRecord, *memory.TaskApprovalStore) {
	t.Helper()
	ctx := t.Context()
	backend, err := memory.NewTaskApprovalStore(log, store)
	if err != nil {
		t.Fatal(err)
	}
	paused, err := PauseTask(ctx, backend, task, req, resp)
	if err != nil {
		t.Fatal(err)
	}
	approved, err := backend.DecideTaskApproval(ctx, &pb.DecideTaskApprovalRequest{
		Id: paused.Id, Owner: paused.Owner, Revision: paused.Revision,
		Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_BUDGET_EXTENSION, ExtraBudget: &pb.TaskBudget{ToolCalls: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := memory.NewTaskApprovalStore(log, store)
	if err != nil {
		t.Fatal(err)
	}
	caps := BudgetCaps{MaxToolCalls: 1}
	runner := TaskRunner{Backend: fresh, Agent: agent, Resolve: func(context.Context, string, string) (TaskAuthority, error) {
		return TaskAuthority{Claims: req.Claims, Caps: caps}, nil
	}}
	task, err = runner.Resume(ctx, &pb.ClaimTaskApprovalRequest{Id: task.Id, Owner: task.Owner, Actor: task.Actor, Revision: approved.Record.Revision})
	if err != nil {
		t.Fatal(err)
	}
	return task, fresh
}

func TestSliceReceiptRejectsWithheldFileEvidence(t *testing.T) {
	for _, tc := range []struct {
		name       string
		sizes      []int
		pause      bool
		checkpoint bool
	}{
		{"shortened before the first view", []int{14000}, false, false},
		{"fully shown until the final request", []int{7000, 7000}, false, false},
		{"withheld after durable budget resume", []int{7000, 7000}, true, false},
		{"checkpoint mentions withheld file after durable budget resume", []int{7000, 7000}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := memory.ReviewKey{Owner: "user:alice", BotID: "bot", Repository: "acme/app", PRNumber: 7,
				HeadSHA: strings.Repeat("a", 40), BaseSHA: strings.Repeat("b", 40), ProfileSkill: "review", ProfileVersion: "1"}
			in := readiness.PlanInput{Key: key}
			var calls []ToolCall
			for i := range tc.sizes {
				path := fmt.Sprintf("f%d.go", i)
				in.Files = append(in.Files, github.ChangedFile{Filename: path, Status: "modified"})
				calls = append(calls, ToolCall{ID: path, Name: readiness.ToolFile,
					Arguments: fmt.Sprintf(`{"owner":"acme","repo":"app","path":%q,"ref":%q}`, path, key.HeadSHA)})
			}
			plans, err := readiness.PlanSlices(in)
			if err != nil || len(plans) != 1 {
				t.Fatalf("plan = %v, err = %v", plans, err)
			}
			env := newWindowAgent(t, 8192, func(req ChatRequest, i int) (MockResponse, error) {
				if tc.checkpoint && i >= len(calls) {
					return checkpointCoverageReply(t, req, i == len(calls)), nil
				}
				return coverageWindowReply(t, req, i, calls, tc.sizes[0]), nil
			})
			env.agent.cfg.ContextBudget.TurnCheckpoints = tc.checkpoint
			if err := env.reg.Register(&types.ToolDef{Name: readiness.ToolFile, Path: BuiltinScheme + readiness.ToolFile, RiskTier: types.RiskReversible}); err != nil {
				t.Fatal(err)
			}
			runs := 0
			builtins := newTestDispatcher()
			if err := builtins.Register(readiness.ToolFile, func(_ context.Context, args map[string]string) ([]byte, int, error) {
				size := tc.sizes[runs]
				runs++
				data, err := json.Marshal(map[string]any{"path": args["path"], "ref": args["ref"], "content": strings.Repeat("x", size),
					"start_line": 1, "end_line": 1, "total_lines": 1, "truncated": false})
				return []byte(wrappedToolOutput(readiness.ToolFile, string(data))), 0, err
			}); err != nil {
				t.Fatal(err)
			}
			env.executor.SetBuiltins(builtins)
			store := newTestEnv(t).store
			memorytest.ActivateConnectorProvenance(t, store)
			log := &taskTestLog{fsm: memory.NewFSM(store)}
			backend, err := memory.NewTaskApprovalStore(log, store)
			if err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()
			created, err := backend.CreateTaskApproval(ctx, &pb.CreateTaskApprovalRequest{Owner: key.Owner, Actor: key.Owner})
			if err != nil {
				t.Fatal(err)
			}
			task := created.Record
			scope := turn.TaskScope{ID: task.Id, Owner: task.Owner, Actor: task.Actor, ClaimToken: task.ClaimedBy}
			caps := BudgetCaps{}
			if tc.pause {
				caps.MaxToolCalls = 1
			}
			req := ProcessMessageRequest{Message: "review it", Claims: &types.Claims{UserID: "alice", Scope: "*"}, TurnID: "t1", Budget: mkBudget(t, caps)}
			resp, err := env.agent.RunToolCallLoop(WithTaskExecution(ctx, scope, backend.CheckGrantTaskApproval), req)
			if err != nil {
				t.Fatal(err)
			}
			if resp.NeedsConfirmation != tc.pause {
				t.Fatalf("confirmation=%v, want %v", resp.NeedsConfirmation, tc.pause)
			}
			wantReceipts := len(calls)
			if tc.pause {
				if runs != 1 {
					t.Fatalf("ran %d tools before the budget wait, want 1", runs)
				}
				task, backend = extendBudgetAndResume(t, log, store, env.agent, task, req, resp)
				wantReceipts++ // The budget-required attempt is also retained.
			} else {
				task, err = FinishTask(ctx, backend, task, resp, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
			}
			stored, err := backend.GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Id: task.Id, Owner: key.Owner})
			if err != nil {
				t.Fatal(err)
			}
			task = stored.Record
			if runs != len(calls) || len(task.Receipts) != wantReceipts ||
				task.Receipts[0].ExecutionStatus != turn.ReceiptExecuted ||
				!strings.Contains(task.Receipts[0].Output, strings.Repeat("x", tc.sizes[0])) {
				t.Fatalf("expected %d executions and %d intact receipts, got %d runs and %d receipts", len(calls), wantReceipts, runs, len(task.Receipts))
			}
			plan := plans[0]
			recheck := readiness.Recheck{HeadSHA: key.HeadSHA, BaseSHA: key.BaseSHA}
			dispatch := readiness.Dispatch{InboxID: "inbox-1", TaskID: task.Id, PlanID: plan.SliceID}
			got, err := readiness.SliceReceipt(plan, task, recheck, dispatch, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			var wantCovered []string
			if len(calls) > 1 {
				wantCovered = []string{"head:f1.go"}
			}
			if got.Status != pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_PARTIAL ||
				!slices.Equal(got.MissingPaths, []string{"head:f0.go"}) || !slices.Equal(got.CoveredPaths, wantCovered) {
				t.Fatalf("got %s, covered %v, missing %v; want PARTIAL, covered %v, missing head:f0.go", got.Status, got.CoveredPaths, got.MissingPaths, wantCovered)
			}
		})
	}
}

func coverageWindowReply(t *testing.T, req ChatRequest, i int, calls []ToolCall, firstSize int) MockResponse {
	t.Helper()
	if i == 1 && len(calls) > 1 && !hasToolResult(req.Messages, calls[0].ID, strings.Repeat("x", firstSize)) {
		t.Error("first read was not shown in full before the final round")
	}
	if i < len(calls) {
		return MockResponse{ToolCalls: calls[i : i+1]}
	}
	if !hasToolResult(req.Messages, calls[0].ID, "were withheld") {
		t.Error("final request did not withhold the oldest result")
	}
	return MockResponse{Content: "I reviewed every file in full."}
}

func checkpointCoverageReply(t *testing.T, req ChatRequest, summarizing bool) MockResponse {
	t.Helper()
	const finding = "f0.go: the first branch has an off-by-one error"
	last := req.Messages[len(req.Messages)-1]
	if summarizing {
		if !strings.HasPrefix(last.Content, checkpointPrompt) || !hasToolResult(req.Messages, "f0.go", strings.Repeat("x", 7000)) {
			t.Fatal("checkpoint request did not include the full early result")
		}
		return MockResponse{Content: finding}
	}
	if !isTurnCheckpoint(last) || !strings.Contains(last.Content, finding) || !hasToolResult(req.Messages, "f0.go", "were withheld") {
		t.Fatal("final request should carry the finding and mark the early tool output as withheld")
	}
	return MockResponse{Content: finding}
}

func TestContextOverflowBreakdown(t *testing.T) {
	for _, tc := range []struct {
		name, recall      string
		includeCheckpoint bool
	}{
		{name: "without recall"},
		{name: "with recall", recall: "recalled facts"},
		{name: "after omitting checkpoint", recall: "recalled facts", includeCheckpoint: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			system := Message{Role: "system", Content: strings.Repeat("fixed prompt ", 4000)}
			summary := Message{Role: "user", Content: replaySummaryPrefix + "Earlier notes"}
			history := Message{Role: "assistant", Content: "Earlier reply"}
			live := Message{Role: "user", Content: "Current question"}
			user := live
			if tc.recall != "" {
				user.Content = tc.recall + "\n\n" + user.Content
			}
			messages := []Message{system, summary, history, user}
			if tc.includeCheckpoint {
				messages = append(messages, Message{Role: turn.RoleCheckpoint, Content: "checkpoint"})
			}
			req := ChatRequest{Messages: messages, Tools: []Tool{{Name: "lookup"}}, recalledContext: tc.recall}
			a := windowChainAgent(ProviderEntry{Label: "small"}, ProviderEntry{Label: "large"}, types.TrustPrivate)
			_, fit, err := a.fitAttempt(t.Context(), req, ProviderEntry{ContextTokens: 8192})
			refused, ok := errors.AsType[*ContextWindowError](err)
			if !ok {
				t.Fatalf("expected overflow, got %v", err)
			}
			want := turn.ContextBreakdown{
				SystemPrompt: estimateTokens(system), ToolDefinitions: estimateToolDefinitions(req.Tools),
				RecalledContext: estimateTokens(user) - estimateTokens(live), Summary: estimateTokens(summary),
				ReplayedHistory: estimateTokens(history), LiveEvidence: estimateTokens(live),
			}
			if refused.Breakdown != want || fit.estimatedAfter != requestTokens(messages[:4], req.Tools) {
				t.Fatalf("overflow = %+v, want %+v", refused, want)
			}
			usage := responseFromProto(responseToProto(&turn.Response{ContextUsage: refused.usage()})).ContextUsage
			if *usage.Overflow != want || usage.WindowTokens != 8192 || usage.ReserveTokens != DefaultResponseReserveTokens {
				t.Fatalf("overflow lost its breakdown or window in transit: %+v", usage)
			}
		})
	}
}
