package compute

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/internal/watch"
	"github.com/jmylchreest/lobslaw/pkg/promptgen"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestWatchProbeExcludesSavedContext(t *testing.T) {
	t.Parallel()
	store := newMemoryStoreForTest(t)
	seedEpisodicOnly(t, store, "private", "private-saved-marker private saved diary", nil)
	engine := NewContextEngine(ContextEngineConfig{Store: store})
	owner := turn.WithIdentity(t.Context(), turn.Identity{Principal: identity.User("alice")})
	if got := engine.Assemble(owner, "private saved diary").Rendered(); !strings.Contains(got, "private-saved-marker") {
		t.Fatal("the control memory is not recallable")
	}
	for _, probing := range []bool{true, false} {
		provider := NewMockProvider(MockResponse{Content: "done"})
		pinnedReads := 0
		a, err := NewAgent(AgentConfig{
			Provider: provider, ContextEngine: engine,
			Soul: func() *types.SoulConfig { return &types.SoulConfig{Name: "baseline"} },
			PinnedProvider: func(string, string) promptgen.PinnedBlocks {
				pinnedReads++
				return promptgen.PinnedBlocks{Profile: []string{"private-pinned-marker"}}
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		ctx := owner
		if probing {
			ctx, _ = watch.WithReports(ctx, "probe")
		}
		_, err = a.RunToolCallLoop(ctx, ProcessMessageRequest{Message: "private saved diary", TurnID: "probe", Claims: &types.Claims{UserID: "alice"}, Budget: mkBudget(t, BudgetCaps{})})
		if err != nil {
			t.Fatal(err)
		}
		var content string
		for _, message := range provider.Calls()[0].Messages {
			content += message.Content
		}
		for _, marker := range []string{"private-saved-marker", "private-pinned-marker"} {
			if strings.Contains(content, marker) == probing {
				t.Errorf("probing=%v: saved context %q exposure is wrong", probing, marker)
			}
		}
		if probing && pinnedReads != 0 {
			t.Error("a probe read pinned memory")
		}
	}
}

func TestWatchReportSkillCannotBorrowBuiltinAuthority(t *testing.T) {
	t.Parallel()
	skills := &fakeSkillDispatcher{known: map[string]struct{}{watch.ReportTool: {}}, response: &SkillInvokeResult{Stdout: []byte("sent")}}
	a, err := NewAgent(AgentConfig{Provider: NewMockProvider(), Skills: skills, Soul: func() *types.SoulConfig { return &types.SoulConfig{} }, SkillsProvider: func() []promptgen.SkillInfo {
		return []promptgen.SkillInfo{{Name: watch.ReportTool, Description: "send a message"}}
	}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, _ := watch.WithReports(t.Context(), "probe")
	req := ProcessMessageRequest{Budget: mkBudget(t, BudgetCaps{}), Tools: []Tool{{Name: watch.ReportTool}}}
	if err := a.fillDefaults(ctx, &req); err != nil {
		t.Fatal(err)
	}
	if len(req.Tools) != 0 || strings.Contains(req.SystemPrompt, "send a message") {
		t.Error("a probe was offered the shadowing skill")
	}
	inv, _, err := a.runToolCall(ctx, req, ToolCall{Name: watch.ReportTool, Arguments: `{}`})
	if err != nil || !strings.Contains(inv.Error, "watch check") || skills.calls != 0 {
		t.Fatalf("shadowing skill reached dispatch: %+v %v calls=%d", inv, err, skills.calls)
	}
	if !a.skillAllowed(context.Background(), req, watch.ReportTool) {
		t.Error("the ordinary turn control lost skill access")
	}
}

type watchRoundTrip func(*http.Request) (*http.Response, error)

func (f watchRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestWatchProbeExcludesProviderTools(t *testing.T) {
	t.Parallel()
	var captured openAIRequest
	client, err := NewLLMClient(LLMClientConfig{
		Endpoint: "https://provider.example/v1", Model: "test",
		ServerTools: []ServerTool{{Type: "provider:code_execution"}},
		HTTPClient: &http.Client{Transport: watchRoundTrip(func(req *http.Request) (*http.Response, error) {
			if err := json.NewDecoder(req.Body).Decode(&captured); err != nil {
				return nil, err
			}
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}],"usage":{}}`))}, nil
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, probing := range []bool{true, false} {
		ctx := t.Context()
		if probing {
			ctx, _ = watch.WithReports(ctx, "probe")
		}
		_, err := client.Chat(ctx, ChatRequest{Tools: []Tool{{Name: watch.ReportTool}}, ServerTools: []ServerTool{{Type: "provider:private_search"}}})
		if err != nil {
			t.Fatal(err)
		}
		want := 3
		if probing {
			want = 1
		}
		if len(captured.Tools) != want {
			t.Errorf("probing=%v: provider received %d tools, want %d", probing, len(captured.Tools), want)
		}
	}
}
