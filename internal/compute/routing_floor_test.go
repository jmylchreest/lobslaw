package compute

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// routingFloorAgent probes auxiliary calls inside real tool execution on each execution leg.
func routingFloorAgent(t *testing.T, script ScriptFunc) (*agentEnv, *int, *MockProvider) {
	t.Helper()
	env := newWindowAgent(t, 0, script)
	entry, _ := env.agent.cfg.Providers.Get("small")
	entry.TrustTier = types.TrustLocal
	env.agent.cfg.Providers.Register(entry)
	resolver, err := NewResolver(&config.ComputeConfig{
		Providers: []config.ProviderConfig{{Label: "small", Endpoint: "https://example.invalid", Model: "small", TrustTier: types.TrustLocal}},
		Chains:    []config.ChainConfig{{Label: "private-work", MinTrustTier: types.TrustLocal, Trigger: config.ChainTriggerConfig{MinComplexity: 70}, Steps: []config.ChainStepConfig{{Provider: "small"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	env.agent.cfg.Resolver = resolver
	remote := NewMockProvider(MockResponse{Content: "must not be sent"})
	local := NewMockProviderFunc(func(ChatRequest, int) (MockResponse, error) {
		return MockResponse{Content: "local notes"}, nil
	})
	runs := new(int)
	dispatcher := newTestDispatcher()
	if err := env.reg.Register(&types.ToolDef{Name: "floor_probe", Path: BuiltinScheme + "floor_probe", RiskTier: types.RiskReversible}); err != nil {
		t.Fatal(err)
	}
	if err := dispatcher.Register("floor_probe", func(ctx context.Context, _ map[string]string) ([]byte, int, error) {
		*runs++
		if _, err := NewLLMSummarizer(remote, "", SummarizerConfig{ProviderTrust: types.TrustPublic}).SummarizeConversation(ctx, "", []Message{{Role: "user", Content: "private"}}); !errors.Is(err, ErrSummaryWithheld) {
			t.Errorf("remote auxiliary call was not withheld: %v", err)
		}
		if _, err := NewLLMSummarizer(local, "", SummarizerConfig{ProviderTrust: types.TrustLocal}).SummarizeConversation(ctx, "", []Message{{Role: "user", Content: "private"}}); err != nil {
			t.Errorf("local auxiliary call: %v", err)
		}
		return []byte("probed"), 0, nil
	}); err != nil {
		t.Fatal(err)
	}
	env.executor.SetBuiltins(dispatcher)
	return env, runs, remote
}

func TestCheckpointKeepsRoutingFloor(t *testing.T) {
	for _, localOnly := range []bool{false, true} {
		t.Run(map[bool]string{false: "routing only", true: "genuine restriction"}[localOnly], func(t *testing.T) {
			env, runs, remote := routingFloorAgent(t, func(_ ChatRequest, i int) (MockResponse, error) {
				if i == 0 {
					return MockResponse{ToolCalls: []ToolCall{{ID: "probe", Name: "floor_probe", Arguments: `{}`}}}, nil
				}
				return MockResponse{Content: "done"}, nil
			})
			var saved *pb.Continuation
			ctx := turn.WithCheckpointSink(t.Context(), func(c *pb.Continuation) error {
				if c != nil {
					saved = c
				}
				return nil
			})
			restrictions := &pb.WorkRestrictions{LocalOnly: localOnly, Ceilings: []*pb.ToolCeiling{{Allow: []string{"floor_probe"}}}}
			resp, err := env.agent.RunToolCallLoop(ctx, ProcessMessageRequest{Message: "probe", Hint: HintDeep, Budget: mkBudget(t, BudgetCaps{}), WorkRestrictions: restrictions, Claims: &types.Claims{UserID: "alice", Scope: "*"}})
			if err != nil || resp == nil || resp.RoutingFloor != types.TrustLocal || saved == nil || saved.RoutingMinTrustTier != "local" {
				t.Fatalf("checkpoint lost execution floor: response=%+v saved=%v err=%v", resp, saved, err)
			}
			if saved.WorkRestrictions.GetLocalOnly() != localOnly || len(saved.WorkRestrictions.GetCeilings()) != 1 || resp.WorkRestrictions.GetLocalOnly() != localOnly || *runs != 1 || remote.CallCount() != 0 {
				t.Fatal("checkpoint changed work restrictions or disclosed to an auxiliary provider")
			}
			cont, err := DecodeContinuation(saved, BudgetCaps{})
			if err != nil {
				t.Fatal(err)
			}
			// Removing the selected chain must not remove its saved execution floor.
			env.agent.cfg.Resolver = nil
			env.agent.cfg.PrimaryLabel = "remote"
			public := NewMockProvider(MockResponse{Content: "leaked"})
			env.agent.cfg.Providers.Register(ProviderEntry{Label: "remote", TrustTier: types.TrustPublic, Client: public, Backup: "small"})
			cont.Request.checkpointResume = true
			resumed, err := env.agent.ResumeFromConfirmation(t.Context(), cont.Request, cont.Messages)
			if err != nil || resumed == nil || resumed.Reply != "done" || resumed.RoutingFloor != types.TrustLocal || public.CallCount() != 0 || *runs != 1 {
				t.Fatalf("checkpoint resume lowered its floor or repeated tools: response=%+v err=%v", resumed, err)
			}
		})
	}
}

func TestTriggeredLocalChainConfirmationKeepsFloor(t *testing.T) {
	env, runs, remote := routingFloorAgent(t, func(_ ChatRequest, i int) (MockResponse, error) {
		if i == 0 {
			return MockResponse{ToolCalls: []ToolCall{{ID: "one", Name: "floor_probe", Arguments: `{}`}, {ID: "two", Name: "floor_probe", Arguments: `{}`}}}, nil
		}
		return MockResponse{Content: "done"}, nil
	})
	req := ProcessMessageRequest{Message: "probe twice", Hint: HintDeep, Budget: mkBudget(t, BudgetCaps{MaxToolCalls: 1}), Claims: &types.Claims{UserID: "alice", Scope: "*"}}
	paused, err := env.agent.RunToolCallLoop(t.Context(), req)
	if err != nil || paused == nil || !paused.NeedsConfirmation || *runs != 1 || paused.RoutingFloor != types.TrustLocal || paused.WorkRestrictions.GetLocalOnly() {
		t.Fatalf("triggered chain pause lost floor or invented LocalOnly: response=%+v err=%v", paused, err)
	}
	// A channel carries the response floor into its continuation, independently of restrictions.
	req.RoutingFloor, req.WorkRestrictions = paused.RoutingFloor, paused.WorkRestrictions
	cont, err := DecodeContinuation(EncodeContinuation(&TaskContinuation{Request: req, Messages: paused.Messages}), BudgetCaps{})
	if err != nil {
		t.Fatal(err)
	}
	calls := &[]string{}
	env.agent.cfg.Resolver = nil
	env.agent.cfg.PrimaryLabel = "remote"
	env.agent.cfg.Providers.Register(ProviderEntry{Label: "remote", TrustTier: types.TrustPublic, Backup: "flaky", Client: &scriptedProvider{label: "remote", calls: calls}})
	env.agent.cfg.Providers.Register(ProviderEntry{Label: "flaky", TrustTier: types.TrustLocal, Backup: "backup", Client: &scriptedProvider{label: "flaky", calls: calls, err: Transient(errors.New("unavailable"))}})
	env.agent.cfg.Providers.Register(ProviderEntry{Label: "backup", TrustTier: types.TrustPublic, Backup: "small", Client: &scriptedProvider{label: "backup", calls: calls}})
	resumed, err := env.agent.ResumeFromConfirmation(t.Context(), cont.Request, cont.Messages)
	if err != nil || resumed == nil || resumed.Reply != "done" || resumed.RoutingFloor != types.TrustLocal || resumed.WorkRestrictions.GetLocalOnly() || *runs != 2 || remote.CallCount() != 0 || !slices.Equal(*calls, []string{"flaky"}) {
		t.Fatalf("confirmation resume disclosed or lowered floor: response=%+v runs=%d calls=%v auxiliary=%d err=%v", resumed, *runs, *calls, remote.CallCount(), err)
	}
}

func TestResumedRoutingFloorCombinesCurrentPolicy(t *testing.T) {
	for _, resume := range []bool{false, true} {
		for _, saved := range []types.TrustTier{types.TrustUnset, types.TrustPrivate, types.TrustLocal, types.TrustTier(-1)} {
			a, calls := chainAgent(t, []localOnlyEntry{{label: "remote", tier: types.TrustPublic, backup: "local"}, {label: "local", tier: types.TrustLocal}})
			a.cfg.Soul = func() *types.SoulConfig { return &types.SoulConfig{MinTrustTier: types.TrustLocal} }
			req := ProcessMessageRequest{Message: "hello", RoutingFloor: saved, Budget: mkBudget(t, BudgetCaps{})}
			var resp *ProcessMessageResponse
			var err error
			if resume {
				resp, err = a.ResumeFromConfirmation(t.Context(), req, []Message{{Role: "user", Content: "hello"}})
			} else {
				resp, err = a.RunToolCallLoop(t.Context(), req)
			}
			if saved != types.TrustUnset && !saved.IsValid() {
				if !errors.Is(err, turn.ErrInvalidFloor) || len(*calls) != 0 {
					t.Fatalf("invalid floor dispatched: resume=%v calls=%v err=%v", resume, *calls, err)
				}
				continue
			}
			if err != nil || resp == nil || resp.RoutingFloor != types.TrustLocal || !slices.Equal(*calls, []string{"local"}) {
				t.Fatalf("current policy lost: resume=%v saved=%v calls=%v resp=%+v err=%v", resume, saved, *calls, resp, err)
			}
		}
	}
}
