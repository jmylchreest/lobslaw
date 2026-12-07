package compute

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
)

type deadlineProvider func(context.Context, ChatRequest) (*ChatResponse, error)

func (p deadlineProvider) Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	return p(ctx, req)
}

func TestMainRoleDeadline(t *testing.T) {
	t.Parallel()
	for _, registry := range []bool{false, true} {
		for _, configured := range []time.Duration{0, 5 * time.Minute} {
			for _, parentTimeout := range []time.Duration{0, time.Second, 5 * time.Minute} {
				t.Run(configured.String()+"/"+parentTimeout.String()+"/registry="+map[bool]string{false: "no", true: "yes"}[registry], func(t *testing.T) {
					t.Parallel()
					p := deadlineProvider(func(ctx context.Context, _ ChatRequest) (*ChatResponse, error) {
						deadline, ok := ctx.Deadline()
						want := orDefault(configured, DefaultLLMTimeout)
						if parentTimeout > 0 && (configured <= 0 || parentTimeout < want) {
							want = parentTimeout
						}
						if !ok || time.Until(deadline) <= want-time.Second/2 || time.Until(deadline) > want {
							t.Errorf("main deadline in %v (present=%v), want %v", time.Until(deadline), ok, want)
						}
						return &ChatResponse{Content: "ok"}, nil
					})
					rm, err := NewRoleMap(p, nil)
					if err != nil {
						t.Fatal(err)
					}
					rm.SetTimeouts(0, map[Role]time.Duration{RoleMain: configured})
					a := &Agent{cfg: AgentConfig{Provider: p, Roles: rm, Logger: quietLog()}}
					if registry {
						a.cfg.Providers = NewProviderRegistry()
						a.cfg.Providers.Register(ProviderEntry{Label: "main", Client: p})
						a.cfg.PrimaryLabel = "main"
					}
					ctx := context.Background()
					if parentTimeout > 0 {
						var cancel context.CancelFunc
						ctx, cancel = context.WithTimeout(ctx, parentTimeout)
						defer cancel()
					}
					if _, err := a.dispatchWithBackup(ctx, ChatRequest{}); err != nil {
						t.Fatal(err)
					}
				})
			}
		}
	}
}

func TestMainRoleTimeoutAdvancesBackup(t *testing.T) {
	t.Parallel()
	for _, cancelParent := range []bool{false, true} {
		t.Run(map[bool]string{false: "attempt deadline", true: "parent cancellation"}[cancelParent], func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			primary := deadlineProvider(func(callCtx context.Context, _ ChatRequest) (*ChatResponse, error) {
				if _, ok := callCtx.Deadline(); !ok {
					return nil, errors.New("main call has no deadline")
				}
				if cancelParent {
					cancel()
				}
				<-callCtx.Done()
				return nil, Permanent(callCtx.Err())
			})
			backupCalled := false
			backup := deadlineProvider(func(callCtx context.Context, _ ChatRequest) (*ChatResponse, error) {
				backupCalled = true
				if callCtx.Err() != nil {
					t.Error("backup inherited expired attempt context")
				}
				return &ChatResponse{Content: "backup"}, nil
			})
			rm, err := NewRoleMap(primary, nil)
			if err != nil {
				t.Fatal(err)
			}
			rm.SetTimeouts(0, map[Role]time.Duration{RoleMain: 20 * time.Millisecond})
			reg := NewProviderRegistry()
			reg.Register(ProviderEntry{Label: "primary", Client: primary, Backup: "backup"})
			reg.Register(ProviderEntry{Label: "backup", Client: backup})
			a := &Agent{cfg: AgentConfig{Roles: rm, Providers: reg, PrimaryLabel: "primary", Logger: quietLog()}}
			resp, err := a.dispatchWithBackup(ctx, ChatRequest{})
			if cancelParent {
				if backupCalled || !errors.Is(err, context.Canceled) {
					t.Fatalf("parent cancellation: backup=%v err=%v", backupCalled, err)
				}
			} else if err != nil || !backupCalled || resp.resp.Content != "backup" {
				t.Fatalf("attempt timeout should fail over: backup=%v resp=%v err=%v", backupCalled, resp, err)
			}
		})
	}
}

func TestSummariserRoleDeadline(t *testing.T) {
	t.Parallel()
	provider := deadlineProvider(func(ctx context.Context, _ ChatRequest) (*ChatResponse, error) {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) <= 4*time.Second || time.Until(deadline) > 5*time.Second {
			t.Errorf("summariser deadline in %v (present=%v), want about 5s", time.Until(deadline), ok)
		}
		return &ChatResponse{Content: "durable fact"}, nil
	})
	rm, err := NewRoleMap(provider, nil)
	if err != nil {
		t.Fatal(err)
	}
	rm.SetTimeouts(0, map[Role]time.Duration{RoleSummariser: 5 * time.Second})
	s := NewDreamSummarizer(rm.ForWithTimeout(RoleSummariser), "m", quietLog(), nil)
	if _, _, err := s.Summarize(context.Background(), []string{"event"}); err != nil {
		t.Fatal(err)
	}
}

func TestLeaseLossSkipsDetachedSummary(t *testing.T) {
	for _, mode := range []string{"lease loss", "caller then lease loss", "hard timeout"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			lost := make(chan struct{})
			ctx = turn.WithLeaseLoss(ctx, lost)
			calls := 0
			provider := deadlineProvider(func(callCtx context.Context, _ ChatRequest) (*ChatResponse, error) {
				calls++
				if calls > 1 {
					if callCtx.Err() != nil {
						t.Error("summary inherited cancelled context")
					}
					return &ChatResponse{Content: "timeout summary"}, nil
				}
				switch mode {
				case "lease loss":
					close(lost)
					cancel(turn.ErrLeaseLost)
				case "caller then lease loss":
					cancel(context.Canceled)
					close(lost)
				}
				<-callCtx.Done()
				return nil, callCtx.Err()
			})
			env := newTestEnv(t)
			a, err := NewAgent(AgentConfig{Provider: provider, Executor: env.executor})
			if err != nil {
				t.Fatal(err)
			}
			if mode == "hard timeout" {
				var stop context.CancelFunc
				ctx, stop = context.WithTimeout(ctx, time.Second)
				defer stop()
			}
			resp, err := a.RunToolCallLoop(ctx, ProcessMessageRequest{Budget: mkBudget(t, BudgetCaps{})})
			if mode == "hard timeout" {
				if err != nil || calls != 2 || resp == nil || resp.Reply != "timeout summary" {
					t.Fatalf("timeout: calls=%d resp=%+v err=%v", calls, resp, err)
				}
			} else if calls != 1 || !errors.Is(err, turn.ErrLeaseLost) {
				t.Fatalf("ownership loss: calls=%d err=%v", calls, err)
			}
		})
	}
}

func TestLeaseLossStopsTimeoutSummary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lost := make(chan struct{})
		ctx, stop := context.WithTimeout(turn.WithLeaseLoss(t.Context(), lost), time.Second)
		defer stop()
		calls := 0
		provider := deadlineProvider(func(callCtx context.Context, _ ChatRequest) (*ChatResponse, error) {
			calls++
			if calls > 1 {
				close(lost)
			}
			<-callCtx.Done()
			return nil, callCtx.Err()
		})
		env := newTestEnv(t)
		a, err := NewAgent(AgentConfig{Provider: provider, Executor: env.executor, SummaryTimeout: time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		_, err = a.RunToolCallLoop(ctx, ProcessMessageRequest{Budget: mkBudget(t, BudgetCaps{})})
		// The timeout ends the first call; losing the lease must end the summary well before its minute.
		if calls != 2 || !errors.Is(err, turn.ErrLeaseLost) || time.Since(start) >= time.Minute {
			t.Fatalf("calls=%d err=%v after %v", calls, err, time.Since(start))
		}
	})
}

func TestLeaseLossBeforeReplyIngest(t *testing.T) {
	for _, summary := range []bool{false, true} {
		for _, loseLease := range []bool{false, true} {
			t.Run(fmt.Sprintf("summary=%v/lost=%v", summary, loseLease), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					lost := make(chan struct{})
					ctx := turn.WithProvenance(turn.WithLeaseLoss(t.Context(), lost), turn.ProvenanceClean)
					if summary {
						var cancel context.CancelFunc
						ctx, cancel = context.WithTimeout(ctx, time.Second)
						defer cancel()
					}
					calls := 0
					provider := deadlineProvider(func(callCtx context.Context, _ ChatRequest) (*ChatResponse, error) {
						calls++
						if summary && calls == 1 {
							<-callCtx.Done()
							return nil, callCtx.Err()
						}
						if loseLease {
							close(lost)
						}
						return &ChatResponse{Content: "completed reply"}, nil
					})
					ingester := newCapturingIngester()
					env := newTestEnv(t)
					a, err := NewAgent(AgentConfig{Provider: provider, Executor: env.executor, EpisodicIngester: ingester})
					if err != nil {
						t.Fatal(err)
					}
					resp, err := a.RunToolCallLoop(ctx, ProcessMessageRequest{Message: "hi", Budget: mkBudget(t, BudgetCaps{})})
					synctest.Wait()
					if loseLease {
						if !errors.Is(err, turn.ErrLeaseLost) {
							t.Errorf("lost turn returned %v", err)
						}
						if len(ingester.got) != 0 {
							t.Fatal("lost turn reached episodic memory")
						}
					} else {
						if err != nil || resp == nil || resp.Reply != "completed reply" {
							t.Fatalf("reply=%+v err=%v", resp, err)
						}
						select {
						case episode := <-ingester.got:
							if episode.AssistReply != resp.Reply {
								t.Fatalf("episode=%+v", episode)
							}
						default:
							t.Fatal("accepted reply was not ingested")
						}
					}
				})
			})
		}
	}
}

func TestEndedRPCBeforeReplyIngest(t *testing.T) {
	for _, summary := range []bool{false, true} {
		t.Run(fmt.Sprintf("summary=%v", summary), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.WithValue(turn.WithProvenance(t.Context(), turn.ProvenanceClean), turnTransportKey{}, true))
			defer cancel()
			provider := deadlineProvider(func(context.Context, ChatRequest) (*ChatResponse, error) {
				// The provider finishes as the RPC ends: its reply has nobody left to receive it.
				cancel()
				return &ChatResponse{Content: "completed reply"}, nil
			})
			ingester := newCapturingIngester()
			env := newTestEnv(t)
			a, err := NewAgent(AgentConfig{Provider: provider, Executor: env.executor, EpisodicIngester: ingester})
			if err != nil {
				t.Fatal(err)
			}
			if summary {
				// No rounds left, so the turn goes straight to the exhaustion summary.
				a.cfg.MaxToolLoops = 0
			}
			_, err = a.RunToolCallLoop(ctx, ProcessMessageRequest{Message: "hi", Budget: mkBudget(t, BudgetCaps{})})
			if !errors.Is(err, context.Canceled) {
				t.Errorf("ended RPC returned %v", err)
			}
			select {
			case episode := <-ingester.got:
				t.Fatalf("ended RPC reached episodic memory: %+v", episode)
			case <-time.After(100 * time.Millisecond):
			}
		})
	}
}
