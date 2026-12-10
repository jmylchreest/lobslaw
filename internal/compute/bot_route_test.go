package compute

import (
	"context"
	"testing"

	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestABotRunsOnTheChainItNames(t *testing.T) {
	t.Parallel()
	localOnly := config.ChainConfig{Label: "local-only", MinTrustTier: types.TrustLocal, Steps: []config.ChainStepConfig{{Provider: "big"}}}
	for _, tc := range []struct {
		name, chain, want string
	}{
		{name: "named chain", chain: "deep", want: "big"},
		{name: "no chain", want: "cheap"},
		{name: "unknown chain", chain: "gone", want: "cheap"},
		{name: "chain below its floor", chain: "local-only", want: "cheap"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// The judge would keep the turn on the primary; only the bot's choice moves it.
			a, calls := routedAgent(t, []config.ChainConfig{deepChainCfg(), localOnly}, `{"complexity": 5, "hint": "fast"}`)
			req := ProcessMessageRequest{Message: "hello", Bot: &BotProfile{ID: "house", ModelRole: tc.chain}}
			ctx := WithRoute(context.Background(), a.resolveRoute(context.Background(), req))
			if _, err := a.dispatchWithBackup(ctx, ChatRequest{}); err != nil {
				t.Fatal(err)
			}
			if len(*calls) == 0 || (*calls)[0] != tc.want {
				t.Errorf("calls = %v, want the turn to start at %s", *calls, tc.want)
			}
		})
	}
}

func TestAResumedBotTurnKeepsItsChain(t *testing.T) {
	t.Parallel()
	a, calls := routedAgent(t, []config.ChainConfig{deepChainCfg()}, "")
	budget, err := NewTurnBudget(BudgetCaps{})
	if err != nil {
		t.Fatal(err)
	}
	req := ProcessMessageRequest{Message: "hello", Budget: budget, Bot: &BotProfile{ID: "house", ModelRole: "deep"}}
	if _, err := a.ResumeFromConfirmation(context.Background(), req, []Message{{Role: "user", Content: "hello"}}); err != nil {
		t.Fatal(err)
	}
	if len(*calls) == 0 || (*calls)[0] != "big" {
		t.Errorf("calls = %v; the resumed turn left the bot's chain", *calls)
	}
}
