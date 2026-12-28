package compute

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

// TestServerToolsMergedIntoRequest — server tools supplied to
// LLMClientConfig appear in the wire-shape tools array alongside
// function tools.
func TestServerToolsMergedIntoRequest(t *testing.T) {
	t.Parallel()
	var captured openAIRequest
	srv := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&captured)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{}}`)
	}))

	client, err := NewLLMClient(LLMClientConfig{
		Endpoint:   "https://provider.example/v1",
		Model:      "test",
		HTTPClient: srv.Client(),
		ServerTools: []ServerTool{
			{Type: "openrouter:web_search", Parameters: map[string]any{"max_results": 5}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Chat(context.Background(), ChatRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(captured.Tools) != 1 {
		t.Fatalf("tools = %d; want 1", len(captured.Tools))
	}
	entry, ok := captured.Tools[0].(map[string]any)
	if !ok {
		t.Fatalf("tool entry not an object: %T", captured.Tools[0])
	}
	if entry["type"] != "openrouter:web_search" {
		t.Errorf("type = %v", entry["type"])
	}
}

func TestTaskRestrictionsFilterProviderTools(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		bot  *BotProfile
		want []string
	}{
		{"unrestricted", nil, []string{"provider:web_search", "provider:code_execution"}},
		{"default tools", &BotProfile{ID: "worker"}, []string{"provider:web_search", "provider:code_execution"}},
		{"restricted", &BotProfile{ID: "worker", Tools: []string{"github_file"}}, nil},
		{"explicit server tool", &BotProfile{ID: "worker", Tools: []string{"github_file", "provider:web_search"}}, []string{"provider:web_search"}},
		{"denied server tool", &BotProfile{ID: "worker", Tools: []string{"provider:web_search"}, Denied: []string{"provider:web_search"}}, nil},
	} {
		for _, resume := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/resume=%v", test.name, resume), func(t *testing.T) {
				var captured openAIRequest
				client, err := NewLLMClient(LLMClientConfig{
					Endpoint: "https://provider.example/v1", Model: "test",
					ServerTools: []ServerTool{{Type: "provider:web_search"}, {Type: "provider:code_execution"}},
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
				a, err := NewAgent(AgentConfig{Provider: client})
				if err != nil {
					t.Fatal(err)
				}
				req := ProcessMessageRequest{Message: "review", Bot: test.bot, Budget: mkBudget(t, BudgetCaps{})}
				if test.bot != nil {
					req.BotID = test.bot.ID
				}
				if resume {
					_, err = a.ResumeFromConfirmation(t.Context(), req, []Message{{Role: "user", Content: "review"}})
				} else {
					_, err = a.RunToolCallLoop(t.Context(), req)
				}
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, tool := range captured.Tools {
					got = append(got, tool.(map[string]any)["type"].(string))
				}
				if !slices.Equal(got, test.want) {
					t.Fatalf("provider tools = %v, want %v", got, test.want)
				}
				// Request-supplied tools pass through the same restriction as configured tools.
				ctx := a.withTaskToolAccess(t.Context(), req)
				_, err = client.Chat(ctx, ChatRequest{ServerTools: []ServerTool{{Type: "provider:private_search"}}})
				if err != nil {
					t.Fatal(err)
				}
				want := len(test.want)
				if test.bot == nil || len(test.bot.Tools) == 0 {
					want++
				}
				if len(captured.Tools) != want {
					t.Fatalf("caller and configured tools = %d, want %d", len(captured.Tools), want)
				}
				if !slices.EqualFunc(client.serverTools, []ServerTool{{Type: "provider:web_search"}, {Type: "provider:code_execution"}}, func(a, b ServerTool) bool { return a.Type == b.Type }) {
					t.Fatal("filter changed the configured tools")
				}
			})
		}
	}
}

func TestBackgroundCallsWithoutServerTools(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		call func(context.Context, *LLMClient) error
	}{
		{"summariser", func(ctx context.Context, client *LLMClient) error {
			_, err := NewLLMSummarizer(client, "test", SummarizerConfig{}).SummarizeConversation(ctx, "", []Message{{Role: "user", Content: "summarise this"}})
			return err
		}},
		{"titler", func(ctx context.Context, client *LLMClient) error {
			_, err := NewLLMTitler(client, "test", types.TrustPublic, 0).Title(ctx, "a conversation summary")
			return err
		}},
		{"request-supplied server tools", func(ctx context.Context, client *LLMClient) error {
			_, err := client.Chat(WithoutServerTools(ctx), ChatRequest{
				Messages:    []Message{{Role: "user", Content: "transform this"}},
				ServerTools: []ServerTool{{Type: "provider:private_search"}},
			})
			return err
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var captured openAIRequest
			calls := 0
			client, err := NewLLMClient(LLMClientConfig{
				Endpoint: "https://provider.example/v1", Model: "test",
				ServerTools: []ServerTool{{Type: "provider:web_search"}},
				HTTPClient: &http.Client{Transport: watchRoundTrip(func(req *http.Request) (*http.Response, error) {
					calls++
					captured = openAIRequest{}
					if err := json.NewDecoder(req.Body).Decode(&captured); err != nil {
						return nil, err
					}
					return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}],"usage":{}}`))}, nil
				})},
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()
			if err := test.call(ctx, client); err != nil {
				t.Fatal(err)
			}
			if calls != 1 || len(captured.Tools) != 0 {
				t.Fatalf("background calls=%d, tools=%v; want one call without tools", calls, captured.Tools)
			}

			// The same provider still supplies its server tools to ordinary turns.
			a, err := NewAgent(AgentConfig{Provider: client})
			if err != nil {
				t.Fatal(err)
			}
			_, err = a.RunToolCallLoop(ctx, ProcessMessageRequest{Message: "hello", Budget: mkBudget(t, BudgetCaps{})})
			if err != nil {
				t.Fatal(err)
			}
			if calls != 2 || len(captured.Tools) != 1 {
				t.Fatalf("after agent turn calls=%d, tools=%v; want two calls and one server tool", calls, captured.Tools)
			}
			if got := captured.Tools[0].(map[string]any)["type"]; got != "provider:web_search" {
				t.Fatalf("agent server tool=%v, want provider:web_search", got)
			}
		})
	}
}
