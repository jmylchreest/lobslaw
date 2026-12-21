package compute

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestContextDefaultsByWindow(t *testing.T) {
	explicit := config.ContextConfig{
		TailTokens: new(1234), CompactMaxSummaryTokens: new(500), CompactToolResultBytes: new(99),
		CompactKeepMessages: new(17), CompactTriggerTokens: new(78),
	}
	zero := config.ContextConfig{
		TailTokens: new(0), HistoryToolResultBytes: new(0), CompactMaxSummaryTokens: new(0),
		CompactToolResultBytes: new(0), CompactKeepMessages: new(0), CompactTriggerTokens: new(0),
	}
	for _, tc := range []struct {
		name                                  string
		file                                  config.ContextConfig
		window                                int
		tail, summary, excerpt, keep, trigger int
		pressure                              bool
	}{
		{name: "unknown", tail: 4000, summary: 600, excerpt: 400, keep: 40, trigger: 1500, pressure: true},
		{name: "32k", window: 32000, tail: 3840, summary: 800, excerpt: 533, keep: 40, trigger: 1500, pressure: true},
		{name: "64k", window: 64000, tail: 7680, summary: 1600, excerpt: 1066, keep: 40, trigger: 1500, pressure: true},
		{name: "128k", window: 128000, tail: 15360, summary: 3200, excerpt: 2133, keep: 40, trigger: 1500, pressure: true},
		{name: "small window", window: 4096, tail: 1000, summary: 256, excerpt: 256, keep: 40, trigger: 1500, pressure: true},
		{name: "large window", window: 2000000, tail: 64000, summary: 8000, excerpt: 4096, keep: 40, trigger: 1500, pressure: true},
		{name: "explicit", file: explicit, window: 64000, tail: 1234, summary: 500, excerpt: 99, keep: 17, trigger: 78},
		{name: "explicit zero", file: zero, window: 64000, tail: 0, summary: 600, excerpt: 400, keep: 40, trigger: 1500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			budget := ContextBudgetFromConfig(tc.file).forWindow(tc.window)
			compactCfg, summaryCfg := CompactionSettings(tc.file, tc.window)
			s := NewLLMSummarizer(NewMockProvider(), "", summaryCfg).(*llmSummarizer)
			c := NewCompactor(newFakeSummaryStore(), s, compactCfg)
			if budget.TailTokens != tc.tail || c.maxSummaryTokens != tc.summary ||
				s.cfg.MaxSummaryTokens != tc.summary || s.cfg.ToolResultBytes != tc.excerpt ||
				c.keepMessages != tc.keep || c.triggerTokens != tc.trigger || c.usePromptPressure != tc.pressure {
				t.Fatalf("tail=%d, summary=%d/%d, excerpt=%d, keep=%d, trigger=%d, pressure=%t",
					budget.TailTokens, c.maxSummaryTokens, s.cfg.MaxSummaryTokens, s.cfg.ToolResultBytes,
					c.keepMessages, c.triggerTokens, c.usePromptPressure)
			}
			if tc.file.HistoryToolResultBytes != nil && budget.HistoryToolResultBytes != *tc.file.HistoryToolResultBytes {
				t.Fatalf("history tool result cap = %d", budget.HistoryToolResultBytes)
			}
		})
	}
}

func TestReplayFollowsFirstSuccessfulProviderWindow(t *testing.T) {
	small := NewMockProviderFunc(func(req ChatRequest, _ int) (MockResponse, error) {
		if req.Messages[len(req.Messages)-1].Content == "fail over" {
			return MockResponse{}, fmt.Errorf("503 unavailable")
		}
		return MockResponse{Content: "ok"}, nil
	})
	large := NewMockProviderFunc(func(ChatRequest, int) (MockResponse, error) {
		return MockResponse{Content: "ok"}, nil
	})
	detection := &contextWindowDetection{client: &LLMClient{model: "large-model"}}
	detection.tokens.Store(127000)
	a := windowChainAgent(
		ProviderEntry{Label: "small", ContextTokens: 61000, Client: small, TrustTier: types.TrustPrivate},
		ProviderEntry{Label: "large", contextDetection: detection, Client: large, TrustTier: types.TrustPrivate}, types.TrustPrivate,
	)
	a.cfg.ContextBudget = ContextBudgetFromConfig(config.ContextConfig{})
	a.cfg.MaxToolLoops = 2
	var history []Message
	for i := range 50 {
		history = append(history, Message{Role: "assistant", Content: fmt.Sprintf("%02d%398s", i, "")})
	}
	for _, tc := range []struct {
		label, input string
		provider     *MockProvider
		want         int
	}{
		{"small", "hello", small, 70},
		{"large", "hello", large, 146},
		{"small", "fail over", large, 146},
	} {
		t.Run(tc.label+"/"+tc.input, func(t *testing.T) {
			// Repeat the history to exceed both replay budgets.
			prior := append(append(append([]Message{}, history...), history...), history...)
			resp, err := a.RunToolCallLoop(WithRoute(t.Context(), &Route{StartLabel: tc.label}), ProcessMessageRequest{
				Message: tc.input, SystemPrompt: "system", ConversationSummary: "prior summary",
				ConversationHistory: prior, Budget: mkBudget(t, BudgetCaps{}), ConnectorProvenance: turn.ProvenanceClean,
			})
			if err != nil {
				t.Fatal(err)
			}
			calls := tc.provider.Calls()
			messages := calls[len(calls)-1].Messages
			if got := len(messages) - 3; got != tc.want {
				t.Fatalf("replayed %d messages, want %d", got, tc.want)
			}
			if resp.TurnStartIndex != tc.want+2 || resp.Messages[resp.TurnStartIndex].Content != tc.input {
				t.Fatalf("turn starts at %d", resp.TurnStartIndex)
			}
		})
	}
}

func TestSummarizerPromptCarriesLengthBudget(t *testing.T) {
	for _, tc := range []struct{ cap, want int }{{0, 600}, {1600, 1600}} {
		t.Run(fmt.Sprint(tc.cap), func(t *testing.T) {
			provider := NewMockProvider(MockResponse{Content: "summary"})
			s := NewLLMSummarizer(provider, "", SummarizerConfig{MaxSummaryTokens: tc.cap, MaxCompletionTokens: 2400})
			_, err := s.SummarizeConversation(t.Context(), "prior", []Message{{Role: "user", Content: "request"}})
			if err != nil {
				t.Fatal(err)
			}
			req := provider.Calls()[0]
			if req.MaxTokens != 2400 || !strings.Contains(req.Messages[0].Content, fmt.Sprintf("Length budget: %d tokens.", tc.want)) {
				t.Fatal("missing summary length budget or completion backstop")
			}
		})
	}
}
