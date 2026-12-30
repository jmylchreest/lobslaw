package compute

import (
	"errors"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestPausedFloorResolvesCurrentTriggeredChain(t *testing.T) {
	env, runs, _ := routingFloorAgent(t, func(_ ChatRequest, i int) (MockResponse, error) {
		if i == 0 {
			return MockResponse{ToolCalls: []ToolCall{{ID: "one", Name: "floor_probe", Arguments: `{}`}, {ID: "two", Name: "floor_probe", Arguments: `{}`}}}, nil
		}
		return MockResponse{Content: "done"}, nil
	})
	req := ProcessMessageRequest{Message: "probe", Hint: HintDeep, Budget: mkBudget(t, BudgetCaps{MaxToolCalls: 1}), Claims: &types.Claims{UserID: "alice", Scope: "*"}}
	paused, err := env.agent.RunToolCallLoop(t.Context(), req)
	if err != nil || !paused.NeedsConfirmation {
		t.Fatalf("pause: %+v %v", paused, err)
	}
	req.RoutingFloor = paused.RoutingFloor
	cont, err := DecodeContinuation(EncodeContinuation(&TaskContinuation{Request: req, Messages: paused.Messages}), BudgetCaps{})
	if err != nil {
		t.Fatal(err)
	}
	public := NewMockProvider(MockResponse{Content: "leaked"})
	env.agent.cfg.PrimaryLabel = "public"
	env.agent.cfg.Providers.Register(ProviderEntry{Label: "public", TrustTier: types.TrustPublic, Client: public})
	judge := NewMockProvider(MockResponse{Content: `{"complexity":90,"hint":"deep"}`})
	env.agent.cfg.Judge = NewJudge(judge, "", env.agent.cfg.Resolver, types.TrustLocal, 0, nil)
	resp, err := env.agent.ResumeFromConfirmation(t.Context(), cont.Request, cont.Messages)
	if err != nil || resp == nil || resp.Reply != "done" || *runs != 2 || public.CallCount() != 0 || judge.CallCount() != 1 {
		t.Fatalf("resume: %+v err=%v runs=%d public=%d judge=%d", resp, err, *runs, public.CallCount(), judge.CallCount())
	}
	env.agent.cfg.Resolver = nil
	_, err = env.agent.ResumeFromConfirmation(t.Context(), cont.Request, cont.Messages)
	var below *ErrBelowTrustFloor
	if !errors.As(err, &below) || !strings.Contains(err.Error(), "paused turn") || strings.Contains(err.Error(), "lower min_trust_tier") {
		t.Fatalf("missing paused-floor guidance: %v", err)
	}
}
