package compute

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestContextRecoveryAnswersAfterToolWork(t *testing.T) {
	t.Parallel()
	const window = 8192
	const latest = "Continue with exactly this request."
	call := ToolCall{ID: "completed", Name: "read_evidence", Arguments: `{"note":"` + strings.Repeat("n", 14_000) + `"}`}
	env, runs := windowAgent(t, window, 100, func(req ChatRequest, index int) (MockResponse, error) {
		switch index {
		case 0:
			if req.Messages[1].Seq != 1 {
				t.Fatal("uncovered history did not make the initial request")
			}
			return MockResponse{ToolCalls: []ToolCall{call}}, nil
		case 1:
			if req.Messages[0].Content != recoveryPrompt || len(req.Tools) != 0 || len(req.ServerTools) != 0 ||
				!strings.Contains(req.Messages[1].Content, "completed") {
				t.Fatal("the bounded fold did not receive the completed tool batch without tools")
			}
			return MockResponse{Content: "Earlier discussion covered the plan. The completed read found evidence."}, nil
		case 2, 3:
			if req.Messages[2].Content != latest || !strings.Contains(req.Messages[1].Content, "completed read") ||
				estimateMessages(req.Messages)+estimateToolDefinitions(req.Tools) > usableTokens(window) {
				t.Fatal("recovery did not send a fitting prompt with the exact request and fold")
			}
			if index == 2 {
				// A model that repeats the completed ID must not dispatch it again.
				return MockResponse{ToolCalls: []ToolCall{{ID: call.ID, Name: call.Name, Arguments: "{}"}}}, nil
			}
			return MockResponse{Content: "Finished using the evidence."}, nil
		default:
			t.Fatal("recovery exceeded one fold and one retry")
			return MockResponse{}, nil
		}
	})
	env.agent.cfg.ContextBudget.TurnCheckpoints = true
	resp, err := env.agent.RunToolCallLoop(t.Context(), ProcessMessageRequest{
		SystemPrompt: "You are a test assistant.", Message: latest, TurnID: "turn-2",
		Claims: &types.Claims{UserID: "alice", Scope: "*"}, Budget: mkBudget(t, BudgetCaps{}),
		ConversationHistory: []Message{
			{Role: "user", Seq: 1, TurnID: "older", Content: strings.Repeat("q", 3500)},
			{Role: "assistant", Seq: 2, TurnID: "older", Content: strings.Repeat("a", 3500)},
		},
	})
	if err != nil || resp.Reply != "Finished using the evidence." {
		t.Fatalf("reply = %+v, err = %v", resp, err)
	}
	if *runs != 1 || len(resp.ToolCalls) != 1 || resp.ToolCalls[0].ExecutionStatus != turn.ReceiptExecuted ||
		resp.ToolCalls[0].Args != call.Arguments || !strings.Contains(resp.ToolCalls[0].Output, strings.Repeat("e", 100)) {
		t.Fatalf("recovery lost or repeated a receipt: calls=%d, receipts=%d", *runs, len(resp.ToolCalls))
	}
	if resp.Messages[resp.TurnStartIndex].Content != latest || !resp.ContextUsage.ToolOutputWithheld {
		t.Fatal("recovery changed the user message or reported folded output as fully visible")
	}
}

func TestContextRecoveryAllowsOneFoldPerProviderAcrossToolRounds(t *testing.T) {
	t.Parallel()
	const latest = "Finish the task."
	call := ToolCall{ID: "completed", Name: "read_evidence",
		Arguments: `{"note":"` + strings.Repeat("n", 14_000) + `"}`}
	env, runs := windowAgent(t, 8192, 100, func(req ChatRequest, index int) (MockResponse, error) {
		switch index {
		case 0:
			return MockResponse{ToolCalls: []ToolCall{call}}, nil
		case 1:
			if req.Messages[0].Content != recoveryPrompt {
				t.Fatal("primary did not fold after local overflow")
			}
			return MockResponse{Content: "The read completed."}, nil
		case 2:
			return MockResponse{}, Permanent(errProviderContextLength)
		default:
			t.Fatal("primary tried to recover again after failover")
			return MockResponse{}, nil
		}
	})
	backup := NewMockProviderFunc(func(req ChatRequest, index int) (MockResponse, error) {
		switch index {
		case 0:
			return MockResponse{ToolCalls: []ToolCall{call}}, nil
		case 1:
			return MockResponse{}, Permanent(errProviderContextLength)
		case 2:
			if req.Messages[0].Content != recoveryPrompt {
				t.Fatal("backup did not get its own recovery attempt")
			}
			return MockResponse{Content: "The earlier turn discussed the plan."}, nil
		case 3:
			if req.Messages[currentTurnStart(req.Messages)].Content != latest {
				t.Fatal("backup retry changed the latest user input")
			}
			return MockResponse{Content: "Done."}, nil
		default:
			t.Fatal("backup exceeded one recovery attempt")
			return MockResponse{}, nil
		}
	})
	providers := env.agent.cfg.Providers
	primary, _ := providers.Get("small")
	primary.Backup = "backup"
	providers.Register(primary)
	providers.Register(ProviderEntry{Label: "backup", Client: backup, ContextTokens: 32768})
	env.agent.cfg.ContextBudget.TurnCheckpoints = true
	resp, err := env.agent.RunToolCallLoop(t.Context(), ProcessMessageRequest{
		SystemPrompt: "Answer concisely.", Message: latest, TurnID: "turn-2",
		Claims: &types.Claims{UserID: "alice", Scope: "*"}, Budget: mkBudget(t, BudgetCaps{}),
		ConversationHistory: []Message{
			{Role: "user", Seq: 1, TurnID: "earlier", Content: strings.Repeat("q", 3500)},
			{Role: "assistant", Seq: 2, TurnID: "earlier", Content: strings.Repeat("a", 3500)},
		},
	})
	if err != nil || resp.Reply != "Done." {
		t.Fatalf("failover reply = %+v, %v", resp, err)
	}
	if *runs != 1 || len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Args != call.Arguments {
		t.Fatalf("failover repeated or changed the tool execution: %d runs, %+v", *runs, resp.ToolCalls)
	}
	if env.mock.CallCount() != 3 || backup.CallCount() != 4 {
		t.Fatalf("provider calls = %d primary, %d backup", env.mock.CallCount(), backup.CallCount())
	}
}

func TestContextRecoveryReusesTrimmedReplayProjection(t *testing.T) {
	t.Parallel()
	const latest = "Continue with the current request."
	call := ToolCall{ID: "read", Name: "read_evidence",
		Arguments: `{"note":"` + strings.Repeat("n", 10_500) + `"}`}
	env, runs := windowAgent(t, 8192, 100, func(req ChatRequest, index int) (MockResponse, error) {
		switch index {
		case 0:
			if req.Messages[1].Seq != 2 || req.Messages[2].Content != latest {
				t.Fatal("initial request did not keep the fitting replay suffix and exact user message")
			}
			return MockResponse{}, Permanent(errProviderContextLength)
		case 1:
			if req.Messages[0].Content != recoveryPrompt ||
				!strings.Contains(req.Messages[1].Content, "retained replay") ||
				strings.Contains(req.Messages[1].Content, "omitted replay") {
				t.Fatal("recovery did not fold only the replay that reached the provider")
			}
			return MockResponse{Content: "Recovered notes."}, nil
		case 2, 3:
			if !strings.Contains(req.Messages[1].Content, "Recovered notes.") || req.Messages[2].Content != latest {
				t.Fatal("request lost the recovery projection or the exact user message")
			}
			if index == 2 {
				return MockResponse{ToolCalls: []ToolCall{call}}, nil
			}
			return MockResponse{Content: "Done."}, nil
		default:
			t.Fatal("unexpected provider call")
			return MockResponse{}, nil
		}
	})
	history := []Message{
		{Role: "user", Seq: 1, TurnID: "old", Content: "omitted replay " + strings.Repeat("o", 16_000)},
		{Role: "user", Seq: 2, TurnID: "recent", Content: "retained replay " + strings.Repeat("r", 2500)},
	}
	before := append([]Message(nil), history...)
	resp, err := env.agent.RunToolCallLoop(t.Context(), ProcessMessageRequest{
		SystemPrompt: "Answer concisely.", Message: latest, TurnID: "current",
		Claims: &types.Claims{UserID: "test-user", Scope: "*"}, Budget: mkBudget(t, BudgetCaps{}),
		ConversationHistory: history,
	})
	if err != nil || resp.Reply != "Done." || env.mock.CallCount() != 4 || *runs != 1 {
		t.Fatalf("recovered turn = %+v, err = %v, provider calls = %d, tool runs = %d", resp, err, env.mock.CallCount(), *runs)
	}
	if !reflect.DeepEqual(history, before) || resp.TurnStartIndex != 2 || resp.Messages[1].Seq != 2 ||
		resp.Messages[resp.TurnStartIndex].Content != latest {
		t.Fatal("recovery changed the source replay or the boundary used to append the new turn")
	}
}

func TestProviderContextRecovery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		cancelOnCall int
		rejected     bool
		budget       bool
		calls        int
	}{
		{name: "provider rejection", calls: 3},
		{name: "only one retry", rejected: true, calls: 3},
		{name: "cancelled during fold", cancelOnCall: 1, calls: 2},
		{name: "cancelled during retry", cancelOnCall: 2, calls: 3},
		{name: "fold reaches spend cap", budget: true, calls: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			env := newWindowAgent(t, 8192, func(req ChatRequest, index int) (MockResponse, error) {
				if tc.cancelOnCall > 0 && index == tc.cancelOnCall {
					cancel()
					return MockResponse{}, context.Canceled
				}
				switch index {
				case 0:
					return MockResponse{}, Permanent(errors.New("prompt exceeds the maximum context length"))
				case 1:
					if req.Messages[0].Content != recoveryPrompt {
						t.Fatal("retry did not fold the replay")
					}
					return MockResponse{Content: "The previous turn discussed the plan.", Usage: Usage{PromptTokens: 1000}}, nil
				default:
					if tc.rejected {
						return MockResponse{}, Permanent(errProviderContextLength)
					}
					return MockResponse{Content: "Done."}, nil
				}
			})
			caps := BudgetCaps{}
			if tc.budget {
				entry, _ := env.agent.cfg.Providers.Get("small")
				entry.Pricing.InputUSDPer1K = 1
				env.agent.cfg.Providers.Register(entry)
				caps.MaxSpendUSD = 0.5
			}
			resp, err := env.agent.RunToolCallLoop(ctx, ProcessMessageRequest{
				SystemPrompt: "Answer concisely.", Message: "Continue.", Budget: mkBudget(t, caps),
				ConversationHistory: []Message{{Role: "user", Seq: 1, Content: strings.Repeat("x", 2500)}},
			})
			switch {
			case tc.cancelOnCall > 0:
				if !errors.Is(err, context.Canceled) || (resp != nil && (resp.Reply != "" || resp.NeedsConfirmation)) {
					t.Fatalf("cancelled recovery returned response %+v and error %v", resp, err)
				}
			case err != nil:
				t.Fatal(err)
			case tc.budget:
				if !resp.NeedsConfirmation || resp.BudgetState.SpendUSD != 1 {
					t.Fatalf("fold spend was not charged before the retry: %+v", resp)
				}
			case tc.rejected:
				if resp.Reply != contextWindowIncompleteText || resp.ContextUsage.Overflow == nil {
					t.Fatalf("refusal lost the ordinary overflow report: %+v", resp)
				}
			case resp.Reply != "Done.":
				t.Fatalf("did not recover from provider refusal: %+v", resp)
			}
			if got := env.mock.CallCount(); got != tc.calls {
				t.Fatalf("got %d provider calls, want %d", got, tc.calls)
			}
		})
	}
}

func TestContextRecoveryStopsWhenFixedPromptOverflows(t *testing.T) {
	t.Parallel()
	const window = 8192
	oversized := strings.Repeat("detail ", 2300)
	for _, part := range []string{"system", "tools", "recall"} {
		t.Run(part, func(t *testing.T) {
			env := newWindowAgent(t, window, func(ChatRequest, int) (MockResponse, error) {
				t.Fatal("fixed prompt overflow reached the provider")
				return MockResponse{}, nil
			})
			req := ProcessMessageRequest{SystemPrompt: "Answer concisely.", Message: "Continue.",
				Budget:              mkBudget(t, BudgetCaps{}),
				ConversationHistory: []Message{{Role: "user", Seq: 1, Content: "Earlier history."}}}
			switch part {
			case "system":
				req.SystemPrompt = oversized
			case "tools":
				req.Tools = []Tool{{Name: "read", Description: oversized}}
			case "recall":
				req.RecalledContext = oversized
			}
			resp, err := env.agent.RunToolCallLoop(t.Context(), req)
			if err != nil || resp.Reply != contextWindowIncompleteText || resp.ContextUsage.Overflow == nil {
				t.Fatalf("fixed prompt refusal = %+v, %v", resp, err)
			}
			split := resp.ContextUsage.Overflow
			buckets := map[string]int{"system": split.SystemPrompt, "tools": split.ToolDefinitions, "recall": split.RecalledContext}
			if buckets[part] <= usableTokens(window) || env.mock.CallCount() != 0 {
				t.Fatalf("wrong overflow breakdown or unexpected request: %+v", split)
			}
		})
	}
}

func TestContextRecoveryDeadlineWrapUp(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"ordinary call", "fold", "retry"} {
		for _, remote := range []bool{false, true} {
			name := phase
			if remote {
				name += "/remote"
			}
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), turnTransportKey{}, remote), time.Second)
					defer cancel()
					var calls []string
					provider := deadlineProvider(func(callCtx context.Context, req ChatRequest) (*ChatResponse, error) {
						last := req.Messages[len(req.Messages)-1].Content
						stage := "ordinary call"
						switch {
						case strings.HasPrefix(last, "This turn has run too long."):
							stage = "wrap-up"
						case req.Messages[0].Content == recoveryPrompt:
							stage = "fold"
						case strings.HasPrefix(req.Messages[1].Content, replaySummaryPrefix):
							stage = "retry"
						}
						calls = append(calls, stage)
						if stage == phase {
							<-callCtx.Done()
							return nil, callCtx.Err()
						}
						switch stage {
						case "ordinary call":
							return nil, Permanent(errProviderContextLength)
						case "fold":
							return &ChatResponse{Content: "Earlier discussion covered the plan."}, nil
						case "wrap-up":
							deadline, ok := callCtx.Deadline()
							if callCtx.Err() != nil || !ok || time.Until(deadline) != 2*time.Second || len(req.Tools) != 0 {
								t.Fatal("wrap-up needs a fresh, bounded context and no tools")
							}
							return &ChatResponse{Content: "Progress before timeout."}, nil
						default:
							t.Fatalf("unexpected call sequence: %v", calls)
							return nil, nil
						}
					})
					registry := NewProviderRegistry()
					registry.Register(ProviderEntry{Label: "small", Client: provider, ContextTokens: 8192})
					agent, err := NewAgent(AgentConfig{Provider: provider, Providers: registry, PrimaryLabel: "small",
						ContextBudget: DefaultContextBudget(), SummaryTimeout: 2 * time.Second, Logger: quietLog()})
					if err != nil {
						t.Fatal(err)
					}
					resp, err := agent.RunToolCallLoop(ctx, ProcessMessageRequest{
						SystemPrompt: "Answer concisely.", Message: "Continue.", Budget: mkBudget(t, BudgetCaps{}),
						Tools:               []Tool{{Name: "read"}},
						ConversationHistory: []Message{{Role: "user", Seq: 1, Content: strings.Repeat("Earlier request. ", 150)}},
					})
					if remote {
						if !errors.Is(err, context.DeadlineExceeded) || (resp != nil && resp.Reply != "") || calls[len(calls)-1] != phase {
							t.Fatalf("abandoned turn returned reply %+v, error %v, calls %v", resp, err, calls)
						}
					} else if err != nil || resp == nil || resp.Reply != "Progress before timeout." ||
						len(calls) < 2 || calls[len(calls)-2] != phase || calls[len(calls)-1] != "wrap-up" {
						t.Fatalf("timeout returned reply %+v, error %v, calls %v", resp, err, calls)
					}
				})
			})
		}
	}
}

func TestContextRecoveryFitsFoldNote(t *testing.T) {
	t.Parallel()
	const window = 8192
	latest := strings.Repeat("current request. ", 690)
	for _, note := range []struct {
		name, text string
	}{
		{"short", "Earlier plan."},
		{"long", "Earlier plan. " + strings.Repeat("More detail about the plan. ", 65)},
	} {
		t.Run(note.name, func(t *testing.T) {
			env := newWindowAgent(t, window, func(req ChatRequest, index int) (MockResponse, error) {
				switch index {
				case 0:
					if req.Messages[0].Content != recoveryPrompt || len(note.text) >= req.MaxTokens*estimatedBytesPerToken {
						t.Fatal("expected local overflow and a fold response within its allowance")
					}
					return MockResponse{Content: note.text}, nil
				case 1:
					if req.Messages[len(req.Messages)-1].Content != latest || !strings.Contains(req.Messages[1].Content, "Earlier plan.") ||
						requestTokens(req.Messages, req.Tools) > usableTokens(window) {
						t.Fatal("retry lost the latest request or a fitting fold note")
					}
					if note.name == "long" && strings.Contains(req.Messages[1].Content, strings.TrimSpace(note.text)) {
						t.Fatal("long note did not need shortening")
					}
					return MockResponse{Content: "Done."}, nil
				default:
					t.Fatal("expected one fold and one retry")
					return MockResponse{}, nil
				}
			})
			resp, err := env.agent.RunToolCallLoop(t.Context(), ProcessMessageRequest{
				SystemPrompt: "Answer concisely.", Message: latest, Budget: mkBudget(t, BudgetCaps{}),
				ConversationHistory: []Message{{Role: "user", Content: strings.Repeat("Earlier request. ", 200)}},
			})
			if err != nil || resp == nil {
				t.Fatalf("recovery with %s note failed: %v", note.name, err)
			}
			if resp.Reply != "Done." || env.mock.CallCount() != 2 {
				t.Fatalf("recovery with %s note returned %q after %d calls", note.name, resp.Reply, env.mock.CallCount())
			}
		})
	}
}

// Near the window limit the fold note has to shrink to fit the retry. Every
// size either answers from a note that still carries the recovered fact or
// keeps the original refusal: never a retry that has lost both the history
// and the note.
func TestContextRecoveryNeverRetriesWithoutNote(t *testing.T) {
	t.Parallel()
	const window = 8192
	note := "Ticket LOB-42 is the one to fix. " + strings.Repeat("More detail about the plan. ", 65)
	var answered, refused int
	for n := 690; n <= 730; n++ {
		latest := strings.Repeat("current request. ", n)
		var retries []ChatRequest
		env := newWindowAgent(t, window, func(req ChatRequest, index int) (MockResponse, error) {
			if index == 0 {
				return MockResponse{Content: note}, nil
			}
			retries = append(retries, req)
			return MockResponse{Content: "Done."}, nil
		})
		resp, err := env.agent.RunToolCallLoop(t.Context(), ProcessMessageRequest{
			SystemPrompt: "Answer concisely.", Message: latest, Budget: mkBudget(t, BudgetCaps{}),
			ConversationHistory: []Message{{Role: "user", Content: strings.Repeat("Earlier request. ", 200)}},
		})
		if err != nil || resp == nil {
			t.Fatalf("n=%d: %v", n, err)
		}
		switch {
		case len(retries) == 1:
			sent := retries[0].Messages
			if sent[len(sent)-1].Content != latest || !strings.Contains(sent[1].Content, "LOB-42") {
				t.Fatalf("n=%d: retry lost the latest request or the recovered note", n)
			}
			answered++
		case len(retries) == 0 && resp.Reply == contextWindowIncompleteText:
			if env.mock.CallCount() != 0 {
				t.Fatalf("n=%d: paid for a fold with no room for its note", n)
			}
			refused++
		default:
			t.Fatalf("n=%d: unexpected outcome %q after %d calls", n, resp.Reply, env.mock.CallCount())
		}
	}
	if answered == 0 || refused == 0 {
		t.Fatalf("boundary not crossed: %d answered, %d refused", answered, refused)
	}
}

func TestRecoveryFitsCompletedResultQuotingConfirmation(t *testing.T) {
	t.Parallel()
	const window = 8192
	call := ToolCall{ID: "manual", Name: "read"}
	for _, body := range []string{"Ordinary output. ", ErrRequireConfirm.Error() + ": example policy. "} {
		result := toolResultMessage(call, ToolInvocation{Output: body + strings.Repeat("reference material ", 800)})
		messages := []Message{
			{Role: "user", Content: "Read the manual."},
			{Role: "assistant", ToolCalls: []ToolCall{call}},
			result,
		}
		fitted, fit, err := fitContextWindow(messages, nil, window, DefaultResponseReserveTokens)
		if err != nil || fit.shortened != 1 || fitted[2].Content == result.Content || pendingRecoveryResult(result) {
			t.Fatalf("completed output beginning %q should fit with withholding, fit %+v, error %v", body, fit, err)
		}
	}
}

func TestRecoveryKeepsPendingRound(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"budget", "prepared approval", "saved refusal"} {
		t.Run(kind, func(t *testing.T) {
			latest := Message{Role: "user", Content: "  Exact latest request\nそのまま  "}
			call := Message{Role: "assistant", ToolCalls: []ToolCall{{ID: "pending", Arguments: `{"value": "original"}`}}}
			pending := Message{Role: "tool", ToolCallID: "pending", Content: strings.Repeat("Exact approval prompt. ", 200)}
			switch kind {
			case "budget":
				pending.BudgetPending = true
			case "prepared approval":
				pending.PreparedToolCall = &turn.PreparedToolCall{
					CallID: "pending", OriginalArguments: call.ToolCalls[0].Arguments,
					Params:    map[string]string{"value": "prepared"},
					Approvals: []turn.PreparedApproval{{Action: "invoke", Resource: "example"}},
				}
			case "saved refusal":
				pending = toolResultMessage(call.ToolCalls[0], ToolInvocation{
					Error: ErrRequireConfirm.Error() + ": " + pending.Content,
				})
			}
			messages := []Message{
				{Role: "user", Content: strings.Repeat("history", 300)},
				latest,
				{Role: "assistant", ToolCalls: []ToolCall{{ID: "completed", Name: "read"}}},
				{Role: "tool", ToolCallID: "completed", Content: strings.Repeat("evidence", 200)},
				call, pending,
			}
			exactPending := pending
			exactPending.PreparedToolCall = pending.PreparedToolCall.Clone()
			refusal := &ContextWindowError{Window: 8192, Usable: 512}
			plan, fold := planRecovery(ChatRequest{Messages: messages}, refusal, true)
			if plan == nil || !strings.Contains(fold.Messages[1].Content, "completed") ||
				strings.Contains(fold.Messages[1].Content, "Exact approval prompt") {
				t.Fatal("recovery did not fold the completed batch separately from the approval")
			}
			got, ok := plan.apply(messages)
			want := []Message{recoverySummary(""), latest, call, exactPending}
			if !ok || !reflect.DeepEqual(got, want) {
				t.Fatalf("recovery changed the live request or approval: %+v", got)
			}
			// If the approval itself is too big, fitting must refuse it intact.
			fitted, _, err := fitContextWindow(got, nil, 8192, 7692)
			if err == nil || !reflect.DeepEqual(fitted, want) {
				t.Fatal("fitting shortened the pending approval")
			}
		})
	}
}

func TestClassifyProviderContextLength(t *testing.T) {
	t.Parallel()
	body := []byte(`{"error":{"code":"context_length_exceeded","message":"request too large"}}`)
	if err := classifyHTTPError(http.StatusBadRequest, body, ""); !providerContextRejected(err) {
		t.Fatalf("context rejection was not recognized: %v", err)
	}
	if err := classifyHTTPError(http.StatusTooManyRequests, body, ""); providerContextRejected(err) {
		t.Fatalf("rate limit was mistaken for a context rejection: %v", err)
	}
}

func TestContextRecoveryProjectionFitsAWindowShrunkAfterTheFold(t *testing.T) {
	t.Parallel()
	const latest = "Continue with the current request."
	detection := &contextWindowDetection{client: &LLMClient{}}
	detection.tokens.Store(16384)
	env, runs := windowAgent(t, 16384, 30_000, func(req ChatRequest, index int) (MockResponse, error) {
		switch index {
		case 0:
			return MockResponse{}, Permanent(errProviderContextLength)
		case 1:
			if req.Messages[0].Content != recoveryPrompt {
				t.Fatal("first rejection did not fold")
			}
			return MockResponse{Content: "Recovered notes."}, nil
		case 2:
			detection.tokens.Store(8192)
			return MockResponse{ToolCalls: []ToolCall{{ID: "read", Name: "read_evidence", Arguments: `{}`}}}, nil
		case 3:
			if req.Messages[0].Content == recoveryPrompt {
				t.Fatal("the shrink caused a second fold")
			}
			if !strings.Contains(req.Messages[1].Content, "Recovered notes.") || req.Messages[2].Content != latest {
				t.Fatal("the projected request lost the fold or the exact user message")
			}
			if got := estimateMessages(req.Messages) + estimateToolDefinitions(req.Tools); got > usableTokens(8192) {
				t.Fatalf("projected request is %d tokens, over the %d the shrunk window allows", got, usableTokens(8192))
			}
			return MockResponse{Content: "Done."}, nil
		default:
			t.Fatal("unexpected provider call")
			return MockResponse{}, nil
		}
	})
	env.agent.cfg.Providers.Register(ProviderEntry{Label: "small", Client: env.mock, contextDetection: detection})
	resp, err := env.agent.RunToolCallLoop(t.Context(), ProcessMessageRequest{
		SystemPrompt: "Answer concisely.", Message: latest, TurnID: "current",
		Claims: &types.Claims{UserID: "test-user", Scope: "*"}, Budget: mkBudget(t, BudgetCaps{}),
		ConversationHistory: []Message{
			{Role: "user", Seq: 1, TurnID: "old", Content: strings.Repeat("o", 6000)},
			{Role: "assistant", Seq: 2, TurnID: "old", Content: strings.Repeat("a", 6000)},
		},
	})
	if err != nil || resp.Reply != "Done." || env.mock.CallCount() != 4 || *runs != 1 {
		t.Fatalf("turn = %+v, err = %v, provider calls = %d, tool runs = %d", resp, err, env.mock.CallCount(), *runs)
	}
	if !resp.ContextUsage.ToolOutputWithheld {
		t.Fatal("the shrunk window did not withhold tool output")
	}
}
