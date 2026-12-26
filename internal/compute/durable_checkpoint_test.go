package compute

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestDurableCheckpointBatchBoundary(t *testing.T) {
	// A failed save no longer stops the turn: TestDurableCheckpointSaveFailureAfterToolRoundDoesNotStopTurn.
	for _, failAt := range []int{0, 1, 3} {
		t.Run(map[int]string{0: "complete", 1: "first invalidation fails", 3: "later invalidation fails"}[failAt], func(t *testing.T) {
			env := newWindowAgent(t, 8192, func(_ ChatRequest, i int) (MockResponse, error) {
				if i < 2 {
					return MockResponse{ToolCalls: []ToolCall{{ID: "write", Name: "write_fixture", Arguments: `{}`}}, Usage: Usage{PromptTokens: 1000}}, nil
				}
				return MockResponse{Content: "done"}, nil
			})
			entry, _ := env.agent.cfg.Providers.Get("small")
			entry.Pricing.InputUSDPer1K = 1
			env.agent.cfg.Providers.Register(entry)
			runs := registerCheckpointWrite(t, env)
			failure := errors.New("checkpoint storage unavailable")
			calls := 0
			var saved *pb.Continuation
			ctx := turn.WithCheckpointSink(t.Context(), func(c *pb.Continuation) error {
				calls++
				if calls == failAt {
					return failure
				}
				if calls%2 == 1 {
					if c != nil || *runs != calls/2 {
						t.Fatal("uncertainty was not marked before dispatch")
					}
					return nil
				}
				if c == nil || *runs != calls/2 || c.ToolCalls != int32(*runs) || c.SpentUsd != float64(*runs) || c.Messages[len(c.Messages)-1].Role != "tool" {
					t.Fatal("checkpoint did not capture a completed batch and its budget")
				}
				saved = c
				return nil
			})
			restrictions := &pb.WorkRestrictions{Ceilings: []*pb.ToolCeiling{{Allow: []string{"write_fixture"}}}}
			resp, err := env.agent.RunToolCallLoop(ctx, ProcessMessageRequest{Message: "write", Claims: &types.Claims{UserID: "alice", Scope: "*"}, Budget: mkBudget(t, BudgetCaps{}), WorkRestrictions: restrictions, UntrustedExposure: true, ConnectorProvenance: turn.ProvenanceDerived})
			if failAt != 0 {
				if !errors.Is(err, failure) || calls != failAt || *runs != failAt/2 {
					t.Fatalf("checkpoint failure allowed further work: calls=%d writes=%d err=%v", calls, *runs, err)
				}
				return
			}
			// The fifth call retires the checkpoint before the answer is recorded.
			if err != nil || resp.Reply != "done" || calls != 5 || saved == nil {
				t.Fatalf("missing batch checkpoints: calls=%d err=%v", calls, err)
			}
			if !saved.UntrustedExposure || saved.ConnectorProvenance != turn.ProvenanceDerived || !proto.Equal(saved.WorkRestrictions, restrictions) || saved.Claims.UserId != "alice" {
				t.Fatal("checkpoint lost authority, restrictions or provenance")
			}
		})
	}
}

func TestDurableCheckpointDoesNotSavePartialBatch(t *testing.T) {
	env := newWindowAgent(t, 8192, func(_ ChatRequest, i int) (MockResponse, error) {
		if i > 0 {
			return MockResponse{Content: "done"}, nil
		}
		return MockResponse{ToolCalls: []ToolCall{{ID: "one", Name: "write_fixture", Arguments: `{}`}, {ID: "two", Name: "write_fixture", Arguments: `{}`}}}, nil
	})
	runs := registerCheckpointWrite(t, env)
	invalidations, saves := 0, 0
	ctx := turn.WithCheckpointSink(t.Context(), func(c *pb.Continuation) error {
		if c == nil {
			invalidations++
		} else {
			saves++
		}
		return nil
	})
	req := ProcessMessageRequest{Message: "write", Claims: &types.Claims{UserID: "alice", Scope: "*"}, Budget: mkBudget(t, BudgetCaps{MaxToolCalls: 1})}
	resp, err := env.agent.RunToolCallLoop(ctx, req)
	if err != nil || !resp.NeedsConfirmation || *runs != 1 || invalidations != 1 || saves != 0 {
		t.Fatalf("partial batch saved: writes=%d invalidations=%d saves=%d err=%v", *runs, invalidations, saves, err)
	}
	req.Budget.Relax()
	resumed, err := env.agent.ResumeFromConfirmation(ctx, req, resp.Messages)
	if err != nil || resumed.Reply != "done" || *runs != 2 || invalidations != 3 || saves != 1 {
		t.Fatalf("resumed batch lost checkpoint or repeated a write: writes=%d invalidations=%d saves=%d err=%v", *runs, invalidations, saves, err)
	}
}

func TestDurableCheckpointSinkDoesNotReachTools(t *testing.T) {
	env := newWindowAgent(t, 8192, func(_ ChatRequest, i int) (MockResponse, error) {
		if i == 0 {
			return MockResponse{ToolCalls: []ToolCall{{ID: "one", Name: "inspect_sink", Arguments: `{}`}}}, nil
		}
		return MockResponse{Content: "done"}, nil
	})
	if err := env.reg.Register(&types.ToolDef{Name: "inspect_sink", Path: BuiltinScheme + "inspect_sink", RiskTier: types.RiskReversible}); err != nil {
		t.Fatal(err)
	}
	dispatcher := newTestDispatcher()
	if err := dispatcher.Register("inspect_sink", func(ctx context.Context, _ map[string]string) ([]byte, int, error) {
		_, sink := turn.TakeCheckpointSink(ctx)
		if sink != nil {
			t.Error("delegated work could overwrite its parent's checkpoint")
		}
		return nil, 0, nil
	}); err != nil {
		t.Fatal(err)
	}
	env.executor.SetBuiltins(dispatcher)
	calls := 0
	ctx := turn.WithCheckpointSink(t.Context(), func(*pb.Continuation) error { calls++; return nil })
	resp, err := env.agent.RunToolCallLoop(ctx, ProcessMessageRequest{Message: "inspect", Claims: &types.Claims{UserID: "alice", Scope: "*"}, Budget: mkBudget(t, BudgetCaps{})})
	if err != nil || resp.Reply != "done" || calls != 3 {
		t.Fatalf("checkpoint sink was not used: calls=%d err=%v", calls, err)
	}
}

// A run that produces any reply hands it to the caller to record, so the last checkpoint call
// must retire the checkpoint first: resuming afterwards would repeat the recorded turn.
func TestDurableCheckpointRetiredBeforeReply(t *testing.T) {
	for name, second := range map[string]func() (MockResponse, error){
		"answer":          func() (MockResponse, error) { return MockResponse{Content: "done"}, nil },
		"failed llm call": func() (MockResponse, error) { return MockResponse{}, errors.New("provider unavailable") },
	} {
		t.Run(name, func(t *testing.T) {
			env := newWindowAgent(t, 8192, func(_ ChatRequest, i int) (MockResponse, error) {
				if i == 0 {
					return MockResponse{ToolCalls: []ToolCall{{ID: "write", Name: "write_fixture", Arguments: `{}`}}}, nil
				}
				return second()
			})
			registerCheckpointWrite(t, env)
			var last *pb.Continuation
			saves := 0
			ctx := turn.WithCheckpointSink(t.Context(), func(c *pb.Continuation) error {
				if c != nil {
					saves++
				}
				last = c
				return nil
			})
			_, _ = env.agent.RunToolCallLoop(ctx, ProcessMessageRequest{Message: "write", Claims: &types.Claims{UserID: "alice", Scope: "*"}, Budget: mkBudget(t, BudgetCaps{})})
			if saves == 0 || last != nil {
				t.Fatalf("checkpoint still resumable after the run replied: saves=%d last=%v", saves, last != nil)
			}
		})
	}
}

// When the checkpoint cannot be retired (the journal is shutting down) the run stops with an
// error instead of writing a fallback reply, so the saved checkpoint stays resumable.
func TestDurableCheckpointUnretiredStopsBeforeFallbackReply(t *testing.T) {
	env := newWindowAgent(t, 8192, func(_ ChatRequest, i int) (MockResponse, error) {
		if i == 0 {
			return MockResponse{ToolCalls: []ToolCall{{ID: "write", Name: "write_fixture", Arguments: `{}`}}}, nil
		}
		return MockResponse{}, context.Canceled
	})
	registerCheckpointWrite(t, env)
	closing := errors.New("chat checkpoint no longer active")
	saved := false
	ctx := turn.WithCheckpointSink(t.Context(), func(c *pb.Continuation) error {
		if c != nil {
			saved = true
			return nil
		}
		if saved {
			return closing
		}
		return nil
	})
	resp, err := env.agent.RunToolCallLoop(ctx, ProcessMessageRequest{Message: "write", Claims: &types.Claims{UserID: "alice", Scope: "*"}, Budget: mkBudget(t, BudgetCaps{})})
	if !errors.Is(err, closing) || (resp != nil && resp.Reply != "") {
		t.Fatalf("an unretirable checkpoint still produced a reply: err=%v resp=%+v", err, resp)
	}
}

// A budget stop retires the checkpoint itself, so a refused retirement stops the turn.
func TestDurableCheckpointBudgetStopSettlesEvenIfSinkRefuses(t *testing.T) {
	// The first round is free; the second round's $1 trips the $0.50 cap after the save.
	env := newWindowAgent(t, 8192, func(_ ChatRequest, i int) (MockResponse, error) {
		if i == 0 {
			return MockResponse{ToolCalls: []ToolCall{{ID: "write", Name: "write_fixture", Arguments: `{}`}}}, nil
		}
		return MockResponse{Content: "done", Usage: Usage{PromptTokens: 1000}}, nil
	})
	entry, _ := env.agent.cfg.Providers.Get("small")
	entry.Pricing.InputUSDPer1K = 1
	env.agent.cfg.Providers.Register(entry)
	registerCheckpointWrite(t, env)
	refused := errors.New("checkpoint sink refuses to retire")
	saved := false
	ctx := turn.WithCheckpointSink(t.Context(), func(c *pb.Continuation) error {
		if c != nil {
			saved = true
			return nil
		}
		if saved {
			return refused
		}
		return nil
	})
	req := ProcessMessageRequest{Message: "write", Claims: &types.Claims{UserID: "alice", Scope: "*"}, Budget: mkBudget(t, BudgetCaps{MaxSpendUSD: 0.5})}
	_, err := env.agent.RunToolCallLoop(ctx, req)
	if !errors.Is(err, refused) {
		t.Fatalf("budget stop did not propagate sink refusal, got err=%v", err)
	}
}

// A failed save after a tool round loses only resumability: the turn still answers.
func TestDurableCheckpointSaveFailureAfterToolRoundDoesNotStopTurn(t *testing.T) {
	env := newWindowAgent(t, 8192, func(_ ChatRequest, i int) (MockResponse, error) {
		if i == 0 {
			return MockResponse{ToolCalls: []ToolCall{{ID: "write", Name: "write_fixture", Arguments: `{}`}}}, nil
		}
		return MockResponse{Content: "done"}, nil
	})
	registerCheckpointWrite(t, env)
	failing := errors.New("checkpoint save failed")
	ctx := turn.WithCheckpointSink(t.Context(), func(c *pb.Continuation) error {
		if c != nil {
			return failing
		}
		return nil
	})
	req := ProcessMessageRequest{Message: "write", Claims: &types.Claims{UserID: "alice", Scope: "*"}, Budget: mkBudget(t, BudgetCaps{})}
	resp, err := env.agent.RunToolCallLoop(ctx, req)
	if err != nil || resp == nil || resp.Reply != "done" {
		t.Fatalf("turn did not complete: err=%v resp=%+v", err, resp)
	}
}

// A failed save after the resumed calls ran loses only resumability: the turn still answers.
func TestDurableCheckpointSaveFailureAfterResumedCallsDoesNotStopTurn(t *testing.T) {
	env := newWindowAgent(t, 8192, func(_ ChatRequest, i int) (MockResponse, error) {
		if i > 0 {
			return MockResponse{Content: "done"}, nil
		}
		return MockResponse{ToolCalls: []ToolCall{{ID: "one", Name: "write_fixture", Arguments: `{}`}, {ID: "two", Name: "write_fixture", Arguments: `{}`}}}, nil
	})
	runs := registerCheckpointWrite(t, env)
	failing := errors.New("checkpoint save failed")
	ctx := turn.WithCheckpointSink(t.Context(), func(c *pb.Continuation) error {
		if c != nil {
			return failing
		}
		return nil
	})
	req := ProcessMessageRequest{Message: "write", Claims: &types.Claims{UserID: "alice", Scope: "*"}, Budget: mkBudget(t, BudgetCaps{MaxToolCalls: 1})}
	resp, err := env.agent.RunToolCallLoop(ctx, req)
	if err != nil || !resp.NeedsConfirmation {
		t.Fatalf("setup: %v", err)
	}
	req.Budget.Relax()
	resumed, err := env.agent.ResumeFromConfirmation(ctx, req, resp.Messages)
	if err != nil || resumed == nil || resumed.Reply != "done" || *runs != 2 {
		t.Fatalf("a failed save after the approved call ended the turn: writes=%d err=%v", *runs, err)
	}
}
