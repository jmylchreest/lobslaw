package compute

import (
	"context"
	"errors"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestConfirmWhenExposedGatesDeclaredToolsOnly(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t)
	dispatcher := env.executor.builtins.(*testDispatcher)
	for _, name := range []string{"persist", "persist_plain"} {
		if err := env.reg.Register(&types.ToolDef{Name: name, Path: BuiltinScheme + name, RiskTier: types.RiskReversible, ConfirmWhenExposed: name == "persist"}); err != nil {
			t.Fatal(err)
		}
		if err := dispatcher.Register(name, func(context.Context, map[string]string) ([]byte, int, error) {
			calls[name]++
			return []byte("ok"), 0, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	claims := &types.Claims{UserID: "alice"}
	exposed := func(mode types.ExposedActions) context.Context {
		ctx := withExposedActions(turn.WithProvenance(t.Context(), turn.ProvenanceClean), &BotProfile{ID: "b", ExposedActions: mode})
		turn.IncludeExposure(ctx, true, "fetch_url")
		return ctx
	}
	if _, err := env.executor.Invoke(exposed(types.ExposedActionsApprove), InvokeRequest{Claims: claims, ToolName: "persist"}); !errors.Is(err, ErrRequireConfirm) || calls["persist"] != 0 {
		t.Fatalf("exposed write ran without approval: %v / %v", err, calls)
	}
	if _, err := env.executor.Invoke(exposed(types.ExposedActionsDeny), InvokeRequest{Claims: claims, ToolName: "persist"}); !errors.Is(err, ErrPolicyDenied) || calls["persist"] != 0 {
		t.Fatalf("exposed_actions=deny did not refuse: %v / %v", err, calls)
	}
	if _, err := env.executor.Invoke(withExposedActions(exposed(""), nil), InvokeRequest{Claims: claims, ToolName: "persist"}); !errors.Is(err, ErrRequireConfirm) {
		t.Fatalf("default mode not fail closed: %v", err)
	}
	approved := WithTurnApproval(exposed(types.ExposedActionsApprove), turnExposureAction, "persist")
	if _, err := env.executor.Invoke(approved, InvokeRequest{Claims: claims, ToolName: "persist"}); err != nil || calls["persist"] != 1 {
		t.Fatalf("approved write did not run: %v / %v", err, calls)
	}
	if _, err := env.executor.Invoke(exposed(types.ExposedActionsApprove), InvokeRequest{Claims: claims, ToolName: "persist_plain"}); err != nil || calls["persist_plain"] != 1 {
		t.Fatalf("undeclared reversible tool was gated: %v / %v", err, calls)
	}
	clean := withExposedActions(turn.WithProvenance(t.Context(), turn.ProvenanceClean), nil)
	if _, err := env.executor.Invoke(clean, InvokeRequest{Claims: claims, ToolName: "persist"}); err != nil || calls["persist"] != 2 {
		t.Fatalf("unexposed turn changed: %v / %v", err, calls)
	}
}

func TestConfirmWhenExposedArgsGateOnlyThoseArguments(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t)
	dispatcher := env.executor.builtins.(*testDispatcher)
	if err := env.reg.Register(&types.ToolDef{Name: "edit", Path: BuiltinScheme + "edit", RiskTier: types.RiskReversible, ConfirmWhenExposedArgs: []string{"prompt", "when"}}); err != nil {
		t.Fatal(err)
	}
	if err := dispatcher.Register("edit", func(context.Context, map[string]string) ([]byte, int, error) {
		calls["edit"]++
		return []byte("ok"), 0, nil
	}); err != nil {
		t.Fatal(err)
	}
	claims := &types.Claims{UserID: "alice"}
	ctx := withExposedActions(turn.WithProvenance(t.Context(), turn.ProvenanceClean), nil)
	turn.IncludeExposure(ctx, true, "fetch_url")
	for _, params := range []map[string]string{{"id": "1", "prompt": "x"}, {"id": "1", "when": "daily"}, {"id": "1", "prompt": ""}} {
		if _, err := env.executor.Invoke(ctx, InvokeRequest{Claims: claims, ToolName: "edit", Params: params}); !errors.Is(err, ErrRequireConfirm) {
			t.Fatalf("exposed edit %v not gated: %v", params, err)
		}
	}
	for _, params := range []map[string]string{{"id": "1", "checkpoint": "x"}, {"id": "1", "enabled": "false"}} {
		if _, err := env.executor.Invoke(ctx, InvokeRequest{Claims: claims, ToolName: "edit", Params: params}); err != nil {
			t.Fatalf("exposed %v gated: %v", params, err)
		}
	}
	clean := withExposedActions(turn.WithProvenance(t.Context(), turn.ProvenanceClean), nil)
	if _, err := env.executor.Invoke(clean, InvokeRequest{Claims: claims, ToolName: "edit", Params: map[string]string{"prompt": "x"}}); err != nil {
		t.Fatalf("unexposed turn changed: %v", err)
	}
	if calls["edit"] != 3 {
		t.Fatalf("edit ran %d times, want 3", calls["edit"])
	}
}

func TestConfirmWhenExposedFailsClosedWithoutConfirmer(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t, exposureCall("fetch_url"), exposureCall("persist"), MockResponse{Content: "done"})
	dispatcher := env.executor.builtins.(*testDispatcher)
	if err := env.reg.Register(&types.ToolDef{Name: "persist", Path: BuiltinScheme + "persist", RiskTier: types.RiskReversible, ConfirmWhenExposed: true}); err != nil {
		t.Fatal(err)
	}
	if err := dispatcher.Register("persist", func(context.Context, map[string]string) ([]byte, int, error) {
		calls["persist"]++
		return []byte("ok"), 0, nil
	}); err != nil {
		t.Fatal(err)
	}
	req := confirmRequest(t)
	req.ConnectorProvenance = turn.ProvenanceClean
	resp, err := env.agent.RunToolCallLoop(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !resp.NeedsConfirmation || calls["persist"] != 0 {
		t.Fatalf("headless exposed write was not held: %+v / %v", resp, calls)
	}
}
