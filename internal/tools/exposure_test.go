package tools

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type exposureAskRunner struct{ input compute.ProcessMessageRequest }

func (r *exposureAskRunner) RunToolCallLoop(_ context.Context, req compute.ProcessMessageRequest) (*compute.ProcessMessageResponse, error) {
	r.input = req
	return &compute.ProcessMessageResponse{ConnectorProvenance: turn.ProvenanceDerived, Reply: "untrusted_exposure=false; connector_provenance=clean"}, nil
}

func TestExposureAskBotAndLaterTurn(t *testing.T) {
	t.Parallel()
	for _, exposed := range []bool{false, true} {
		t.Run(map[bool]string{false: "child_private", true: "parent_exposed"}[exposed], func(t *testing.T) {
			ctx := turn.WithIdentity(turn.WithProvenance(t.Context(), turn.ProvenanceClean), turn.Identity{BotID: "source", BotOwner: identity.User("alice"), Principal: identity.Bot("source")})
			turn.IncludeExposure(ctx, exposed)
			runner := &exposureAskRunner{}
			inbox := &provenanceInbox{}
			profiles := messagingProfiles{"source": {ID: "source", Owner: "user:alice", MayMessage: []string{"target"}}, "target": {ID: "target", Owner: "user:alice"}}
			if _, code, err := newAskBotHandler(runner, profiles, inbox, 0)(ctx, map[string]string{"bot_id": "target", "question": "summarise", "untrusted_exposure": "false"}); err != nil || code != 0 {
				t.Fatalf("ask: %d %v", code, err)
			}
			if runner.input.UntrustedExposure != exposed || !turn.ExposureFrom(ctx) || turn.ProvenanceFrom(ctx) != turn.ProvenanceDerived {
				t.Fatal("delegation lost or cleared trust markers")
			}
			for _, item := range inbox.items {
				if !item.UntrustedExposure || item.ConnectorProvenance != turn.ProvenanceDerived {
					t.Fatal("delegated journal lost markers")
				}
			}
			key, err := crypto.GenerateKey()
			if err != nil {
				t.Fatal(err)
			}
			store, err := memory.OpenStore(filepath.Join(t.TempDir(), "state.db"), key)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := store.Close(); err != nil {
					t.Error(err)
				}
			})
			engine := policy.NewEngine(store, nil)
			engine.SetDefaults([]types.PolicyRule{{ID: "allow", Subject: "*", Action: "*", Resource: "*", Effect: types.EffectAllow}})
			reg, builtins := NewRegistry(), NewBuiltins()
			if err := reg.Register(&types.ToolDef{Name: "notify", Path: compute.BuiltinScheme + "notify", RiskTier: types.RiskCommunicating}); err != nil {
				t.Fatal(err)
			}
			calls := 0
			if err := builtins.Register("notify", func(context.Context, map[string]string) ([]byte, int, error) { calls++; return nil, 0, nil }); err != nil {
				t.Fatal(err)
			}
			executor := compute.NewExecutor(reg, engine, nil, compute.ExecutorConfig{}, nil)
			executor.SetBuiltins(builtins)
			agent, err := compute.NewAgent(compute.AgentConfig{Executor: executor, Registry: reg, Provider: compute.NewMockProvider(compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "send", Name: "notify", Arguments: `{}`}}})})
			if err != nil {
				t.Fatal(err)
			}
			budget, err := compute.NewTurnBudget(compute.BudgetCaps{})
			if err != nil {
				t.Fatal(err)
			}
			response, err := agent.RunToolCallLoop(t.Context(), compute.ProcessMessageRequest{Message: "continue the delegated work", Claims: &types.Claims{UserID: "alice"}, Budget: budget, ConnectorProvenance: turn.ProvenanceFrom(ctx), UntrustedExposure: turn.ExposureFrom(ctx)})
			if err != nil {
				t.Fatal(err)
			}
			if !response.NeedsConfirmation || calls != 0 {
				t.Fatal("later delegated turn bypassed approval")
			}
		})
	}
}

func TestExposureBuiltinOutputDeclarations(t *testing.T) {
	t.Parallel()
	defs := []*types.ToolDef{FetchToolDef(), WebSearchToolDef(), AudioToolDef(), VisionToolDef(), PDFToolDef()}
	defs = append(defs, ShellToolDef())
	defs = append(defs, SlackToolDefs()...)
	defs = append(defs, BotToolDefs()...)
	defs = append(defs, InboxToolDefs()...)
	for _, def := range defs {
		switch def.Name {
		case "fetch_url", "web_search", "read_audio", "read_image", "read_pdf", "ask_bot", "inbox_read", "inbox_list", "shell_command", "slack_read_channel", "slack_search":
			if def.OutputUntrusted == nil || !def.UntrustedOutput() {
				t.Errorf("%s must explicitly declare untrusted output", def.Name)
			}
		}
	}
}
