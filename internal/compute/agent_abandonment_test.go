package compute

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func abandonmentContext(t *testing.T, rpc bool) (context.Context, func(), error) {
	t.Helper()
	if rpc {
		ctx, cancel := context.WithCancel(context.WithValue(t.Context(), turnTransportKey{}, true))
		t.Cleanup(cancel)
		return ctx, cancel, context.Canceled
	}
	lost := make(chan struct{})
	return turn.WithLeaseLoss(t.Context(), lost), func() { close(lost) }, turn.ErrLeaseLost
}

func abandonmentTask(ctx context.Context) context.Context {
	return WithTaskExecution(ctx, turn.TaskScope{ID: "task", Owner: "user:alice", Actor: "user:alice", ClaimToken: "claim"}, func(context.Context, *pb.CheckGrantTaskApprovalRequest) (*pb.CheckGrantTaskApprovalResponse, error) {
		return &pb.CheckGrantTaskApprovalResponse{Granted: true}, nil
	})
}

func assertAbandoned(t *testing.T, resp *turn.Response, err, want error, task bool) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
	if task {
		if resp == nil || len(resp.Messages) == 0 {
			t.Fatal("task lost execution evidence")
		}
	} else if resp != nil {
		t.Fatalf("abandoned chat returned publishable output: %+v", resp)
	}
}

func TestAbandonedProviderToolResult(t *testing.T) {
	for _, rpc := range []bool{false, true} {
		for _, resume := range []bool{false, true} {
			for _, task := range []bool{false, true} {
				t.Run(fmt.Sprintf("rpc=%v/resume=%v/task=%v", rpc, resume, task), func(t *testing.T) {
					ctx, abandon, want := abandonmentContext(t, rpc)
					if task {
						ctx = abandonmentTask(ctx)
					}
					env := newTestEnv(t)
					dispatcher := newTestDispatcher()
					_ = dispatcher.Register("forbidden", func(context.Context, map[string]string) ([]byte, int, error) {
						t.Error("abandoned provider result dispatched a tool")
						return nil, 0, nil
					})
					env.executor.SetBuiltins(dispatcher)
					if err := env.reg.Register(&types.ToolDef{Name: "forbidden", Path: BuiltinScheme + "forbidden", RiskTier: types.RiskReversible}); err != nil {
						t.Fatal(err)
					}
					provider := deadlineProvider(func(context.Context, ChatRequest) (*ChatResponse, error) {
						abandon()
						return &ChatResponse{ToolCalls: []ToolCall{{ID: "call", Name: "forbidden", Arguments: `{}`}}}, nil
					})
					a, err := NewAgent(AgentConfig{Provider: provider, Executor: env.executor})
					if err != nil {
						t.Fatal(err)
					}
					req := turn.Request{Message: "hi", Claims: &types.Claims{UserID: "alice"}}
					var resp *turn.Response
					if resume {
						resp, err = a.Resume(ctx, req, []Message{{Role: "user", Content: "hi"}})
					} else {
						resp, err = a.Run(ctx, req)
					}
					assertAbandoned(t, resp, err, want, task)
					if task && len(resp.Messages) != 1 {
						t.Fatalf("late provider response entered task evidence: %+v", resp.Messages)
					}
				})
			}
		}
	}
}

func TestAbandonedToolBatch(t *testing.T) {
	for _, rpc := range []bool{false, true} {
		for _, resume := range []bool{false, true} {
			for _, before := range []bool{false, true} {
				t.Run(fmt.Sprintf("rpc=%v/resume=%v/before=%v", rpc, resume, before), func(t *testing.T) {
					ctx, abandon, want := abandonmentContext(t, rpc)
					env := newTestEnv(t)
					calls := 0
					dispatcher := newTestDispatcher()
					_ = dispatcher.Register("step", func(context.Context, map[string]string) ([]byte, int, error) {
						calls++
						if before || calls > 1 {
							t.Error("tool dispatched after abandonment")
						} else {
							abandon()
						}
						return []byte("real result"), 0, nil
					})
					env.executor.SetBuiltins(dispatcher)
					if err := env.reg.Register(&types.ToolDef{Name: "step", Path: BuiltinScheme + "step", RiskTier: types.RiskReversible}); err != nil {
						t.Fatal(err)
					}
					batch := []ToolCall{{ID: "one", Name: "step", Arguments: `{}`}, {ID: "two", Name: "step", Arguments: `{}`}}
					provider := deadlineProvider(func(context.Context, ChatRequest) (*ChatResponse, error) {
						if resume || before {
							t.Error("provider called after abandonment")
						}
						return &ChatResponse{ToolCalls: batch}, nil
					})
					a, err := NewAgent(AgentConfig{Provider: provider, Executor: env.executor})
					if err != nil {
						t.Fatal(err)
					}
					if before {
						abandon()
					}
					req := turn.Request{Message: "hi", Claims: &types.Claims{UserID: "alice"}}
					var resp *turn.Response
					if resume {
						ctx = turn.WithTurnApproval(ctx, "*", "*")
						prior := []Message{{Role: "assistant", ToolCalls: batch}, {Role: "tool", ToolCallID: "one", Content: ErrRequireConfirm.Error()}}
						resp, err = a.Resume(ctx, req, prior)
					} else {
						resp, err = a.Run(ctx, req)
					}
					assertAbandoned(t, resp, err, want, false)
					expected := 1
					if before {
						expected = 0
					}
					if calls != expected {
						t.Fatalf("calls = %d, want %d", calls, expected)
					}
				})
			}
		}
	}
}

func TestAbandonedSummaryBoundaries(t *testing.T) {
	for _, rpc := range []bool{false, true} {
		for _, phase := range []string{"entry", "failure", "success"} {
			t.Run(fmt.Sprintf("rpc=%v/%s", rpc, phase), func(t *testing.T) {
				ctx, abandon, want := abandonmentContext(t, rpc)
				calls := 0
				provider := deadlineProvider(func(context.Context, ChatRequest) (*ChatResponse, error) {
					calls++
					if phase == "entry" {
						t.Error("summary provider called after abandonment")
					} else {
						abandon()
					}
					if phase == "failure" {
						return nil, errors.New("provider failed")
					}
					return &ChatResponse{Content: "late summary"}, nil
				})
				a, err := NewAgent(AgentConfig{Provider: provider})
				if err != nil {
					t.Fatal(err)
				}
				if phase == "entry" {
					abandon()
				}
				resp, err := a.forceSummaryReply(ctx, ProcessMessageRequest{Budget: mkBudget(t, BudgetCaps{})}, nil, &ProcessMessageResponse{}, "tool_loop_exhausted")
				if !errors.Is(err, want) {
					t.Fatalf("error = %v, want %v", err, want)
				}
				if resp.Reply != "" || len(resp.Messages) != 0 {
					t.Fatalf("summary published after abandonment: %+v", resp)
				}
			})
		}
	}
}

func TestAbandonedChainStopsNextStep(t *testing.T) {
	for _, rpc := range []bool{false, true} {
		t.Run(fmt.Sprintf("rpc=%v", rpc), func(t *testing.T) {
			ctx, abandon, want := abandonmentContext(t, rpc)
			provider := deadlineProvider(func(context.Context, ChatRequest) (*ChatResponse, error) {
				abandon()
				return &ChatResponse{Content: "late review"}, nil
			})
			reg := NewProviderRegistry()
			reg.Register(ProviderEntry{Label: "first", Client: provider})
			reg.Register(ProviderEntry{Label: "second", Client: deadlineProvider(func(context.Context, ChatRequest) (*ChatResponse, error) {
				t.Error("next chain step ran after abandonment")
				return &ChatResponse{Content: "too late"}, nil
			})})
			a, err := NewAgent(AgentConfig{Provider: provider, Providers: reg, PrimaryLabel: "first"})
			if err != nil {
				t.Fatal(err)
			}
			ctx = WithRoute(ctx, &Route{Steps: []ResolveStep{{}, {Provider: config.ProviderConfig{Label: "first"}}, {Provider: config.ProviderConfig{Label: "second"}}}})
			_, _, err = a.selectedAnswer(ctx, ProcessMessageRequest{Budget: mkBudget(t, BudgetCaps{})}, "draft", nil)
			if !errors.Is(err, want) {
				t.Fatalf("error = %v, want %v", err, want)
			}
		})
	}
}

func TestAbandonedLoopExits(t *testing.T) {
	for _, rpc := range []bool{false, true} {
		for _, task := range []bool{false, true} {
			for _, exit := range []string{"provider error", "tool confirmation", "tool error", "exhaustion"} {
				t.Run(fmt.Sprintf("rpc=%v/task=%v/%s", rpc, task, exit), func(t *testing.T) {
					ctx, abandon, want := abandonmentContext(t, rpc)
					if task {
						ctx = abandonmentTask(ctx)
					}
					env := newTestEnv(t)
					dispatcher := newTestDispatcher()
					_ = dispatcher.Register("stop", func(context.Context, map[string]string) ([]byte, int, error) {
						abandon()
						if exit == "tool confirmation" {
							return nil, 0, ErrRequireConfirm
						}
						return nil, 1, errors.New("tool failed")
					})
					env.executor.SetBuiltins(dispatcher)
					if err := env.reg.Register(&types.ToolDef{Name: "stop", Path: BuiltinScheme + "stop", RiskTier: types.RiskReversible}); err != nil {
						t.Fatal(err)
					}
					calls := 0
					provider := deadlineProvider(func(context.Context, ChatRequest) (*ChatResponse, error) {
						calls++
						if calls > 1 {
							t.Error("provider called after abandonment")
						}
						if exit == "provider error" {
							abandon()
							return nil, errors.New("provider failed")
						}
						return &ChatResponse{ToolCalls: []ToolCall{{ID: "one", Name: "stop", Arguments: `{}`}}}, nil
					})
					a, err := NewAgent(AgentConfig{Provider: provider, Executor: env.executor})
					if err != nil {
						t.Fatal(err)
					}
					if exit == "exhaustion" {
						a.cfg.MaxToolLoops = 1
					}
					resp, err := a.Run(ctx, turn.Request{Message: "hi", Claims: &types.Claims{UserID: "alice"}})
					assertAbandoned(t, resp, err, want, task)
				})
			}
		}
	}
}

func TestAbandonedPublicationHelpers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, abandon, _ := abandonmentContext(t, false)
		ctx = turn.WithProvenance(ctx, turn.ProvenanceClean)
		ingester := newCapturingIngester()
		provider := NewMockProvider()
		roles, err := NewRoleMap(provider, nil)
		if err != nil {
			t.Fatal(err)
		}
		fork, err := NewReviewFork(ReviewConfig{Roles: roles, Store: &recordingStore{}, MemoryTurnInterval: 100})
		if err != nil {
			t.Fatal(err)
		}
		a, err := NewAgent(AgentConfig{Provider: provider, EpisodicIngester: ingester, Review: fork})
		if err != nil {
			t.Fatal(err)
		}
		req := ProcessMessageRequest{Message: "hi", Channel: "rest", ChannelID: "chat", Claims: &types.Claims{UserID: "alice"}}
		abandon()
		a.maybeIngestTurn(ctx, req, "late reply", nil)
		a.considerChatReview(ctx, req, &ProcessMessageResponse{Reply: "late reply"})
		synctest.Wait()
		if len(fork.turns) != 0 {
			t.Fatal("abandoned turn entered chat review")
		}
		select {
		case <-ingester.got:
			t.Fatal("abandoned turn entered episodic memory")
		default:
		}
	})
}

// A provider call's own cost is still recorded when the turn is abandoned as it returns.
func TestAbandonedAccounting(t *testing.T) {
	ctx, abandon, want := abandonmentContext(t, false)
	provider := deadlineProvider(func(ctx context.Context, _ ChatRequest) (*ChatResponse, error) {
		CollectCost(ctx, CostRecord{CostUSD: 2})
		abandon()
		return &ChatResponse{Content: "late reply", Usage: Usage{PromptTokens: 10}}, nil
	})
	a, err := NewAgent(AgentConfig{Provider: provider, Executor: newTestEnv(t).executor})
	if err != nil {
		t.Fatal(err)
	}
	budget := mkBudget(t, BudgetCaps{})
	_, err = a.RunToolCallLoop(ctx, ProcessMessageRequest{Message: "hi", Budget: budget, Claims: &types.Claims{UserID: "alice"}})
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
	if records := budget.Records(); len(records) != 2 || budget.State().SpendUSD != 2 {
		t.Fatalf("lost accounting: %+v, state=%+v", records, budget.State())
	}
}

// Abandonment after the loop's per-call check, during preparation, must still stop the tool starting.
func TestAbandonedBeforeToolStarts(t *testing.T) {
	for _, rpc := range []bool{false, true} {
		t.Run(fmt.Sprintf("executor/rpc=%v", rpc), func(t *testing.T) {
			ctx, abandon, want := abandonmentContext(t, rpc)
			env := newTestEnv(t)
			dispatcher := newTestDispatcher()
			_ = dispatcher.Register("act", func(context.Context, map[string]string) ([]byte, int, error) {
				t.Error("builtin started after abandonment")
				return nil, 0, nil
			})
			env.executor.SetBuiltins(dispatcher)
			if err := env.reg.Register(&types.ToolDef{Name: "act", Path: BuiltinScheme + "act", RiskTier: types.RiskReversible}); err != nil {
				t.Fatal(err)
			}
			abandon()
			if _, err := env.executor.Invoke(ctx, InvokeRequest{ToolName: "act", Params: map[string]string{}, Claims: &types.Claims{UserID: "alice"}}); !errors.Is(err, want) {
				t.Fatalf("error = %v, want %v", err, want)
			}
		})
		t.Run(fmt.Sprintf("skill/rpc=%v", rpc), func(t *testing.T) {
			ctx, abandon, want := abandonmentContext(t, rpc)
			skills := &fakeSkillDispatcher{known: map[string]struct{}{"agenda": {}}}
			a, err := NewAgent(AgentConfig{Provider: NewMockProvider(), Skills: skills})
			if err != nil {
				t.Fatal(err)
			}
			abandon()
			budget := mkBudget(t, BudgetCaps{})
			_, _, err = a.runToolCall(ctx, ProcessMessageRequest{Claims: &types.Claims{UserID: "alice"}, Budget: budget}, ToolCall{ID: "s", Name: "agenda", Arguments: `{}`})
			if !errors.Is(err, want) || skills.calls != 0 {
				t.Fatalf("error = %v, skill calls = %d; want %v and none", err, skills.calls, want)
			}
		})
	}
}

// Ownership lost inside an allowing gate, after Invoke began, must still stop the builtin.
func TestAbandonedDuringToolPreparation(t *testing.T) {
	for _, rpc := range []bool{false, true} {
		t.Run(fmt.Sprintf("rpc=%v", rpc), func(t *testing.T) {
			ctx, abandon, want := abandonmentContext(t, rpc)
			env := newTestEnv(t)
			dispatcher := newTestDispatcher()
			_ = dispatcher.Register("act", func(context.Context, map[string]string) ([]byte, int, error) {
				t.Error("builtin started after abandonment")
				return nil, 0, nil
			})
			env.executor.SetBuiltins(dispatcher)
			if err := env.reg.Register(&types.ToolDef{Name: "act", Path: BuiltinScheme + "act", RiskTier: types.RiskReversible}); err != nil {
				t.Fatal(err)
			}
			gateRan := false
			env.executor.RegisterOperationGate("act", func(context.Context, *types.Claims, map[string]string) error {
				gateRan = true
				abandon()
				return nil
			})
			_, err := env.executor.Invoke(ctx, InvokeRequest{ToolName: "act", Params: map[string]string{}, Claims: &types.Claims{UserID: "alice"}})
			if !gateRan || !errors.Is(err, want) {
				t.Fatalf("gate ran = %v, error = %v; want the gate to run and %v", gateRan, err, want)
			}
		})
	}
}
