package compute

import (
	"errors"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// gateExecutor wires an executor whose only policy rules are the ones a
// test declares, so a wildcard allow is the only thing between an
// irreversible tool and the user. Default rules evaluate in declaration
// order, so a narrower rule must be listed ahead of the wildcard it
// overrides.
func gateExecutor(t *testing.T, rules ...types.PolicyRule) *Executor {
	t.Helper()
	reg := newTestCatalogue()
	for _, def := range []types.ToolDef{
		{Name: "house.unlock_door", Path: "mcp:house.unlock_door", RiskTier: types.RiskIrreversible},
		{Name: "house.lock_door", Path: "mcp:house.lock_door", RiskTier: types.RiskIrreversible},
		{Name: "house.temperature", Path: "mcp:house.temperature", RiskTier: types.RiskCommunicating},
		{Name: "delete", Path: BuiltinScheme + "delete", RiskTier: types.RiskIrreversible},
	} {
		if err := reg.Register(&def); err != nil {
			t.Fatal(err)
		}
	}
	eng := policy.NewEngine(newMemoryStoreForTest(t), nil)
	eng.SetDefaults(rules)
	return NewExecutor(reg, eng, nil, ExecutorConfig{}, nil)
}

// An irreversible MCP tool asks unless a rule names it exactly: a
// wildcard over the server must not waive the confirmation.
func TestIrreversibleMCPAsksUnderWildcardAllow(t *testing.T) {
	t.Parallel()
	claims := &types.Claims{UserID: "alice"}
	wildcard := types.PolicyRule{ID: "allow-house", Subject: "*", Action: "tool:exec", Resource: "house.*", Effect: "allow", Priority: 20}
	exact := types.PolicyRule{ID: "allow-unlock-door", Subject: "*", Action: "tool:exec", Resource: "house.unlock_door", Effect: "allow", Priority: 30}

	t.Run("wildcard allow does not waive", func(t *testing.T) {
		t.Parallel()
		e := gateExecutor(t, wildcard)
		if err := e.checkSkillPolicy(t.Context(), claims, "house.unlock_door", false, ""); !errors.Is(err, ErrRequireConfirm) {
			t.Fatalf("wildcard allow waived an irreversible tool: %v", err)
		}
		if err := e.checkSkillPolicy(t.Context(), claims, "house.temperature", false, ""); err != nil {
			t.Fatalf("communicating tool refused under the same wildcard: %v", err)
		}
	})

	t.Run("exact grant waives", func(t *testing.T) {
		t.Parallel()
		e := gateExecutor(t, exact, wildcard)
		if err := e.checkSkillPolicy(t.Context(), claims, "house.unlock_door", false, ""); err != nil {
			t.Fatalf("exact grant did not waive: %v", err)
		}
		if err := e.checkSkillPolicy(t.Context(), claims, "house.lock_door", false, ""); !errors.Is(err, ErrRequireConfirm) {
			t.Fatalf("exact grant loosened the wildcard for the rest of the server: %v", err)
		}
	})

	t.Run("prior answer waives", func(t *testing.T) {
		t.Parallel()
		e := gateExecutor(t, wildcard)
		ctx := WithTurnApproval(t.Context(), "tool:exec", "house.unlock_door")
		if err := e.checkSkillPolicy(ctx, claims, "house.unlock_door", false, ""); err != nil {
			t.Fatalf("an answer already given did not waive: %v", err)
		}
	})

	t.Run("builtin keeps its own gate", func(t *testing.T) {
		t.Parallel()
		allowAll := types.PolicyRule{ID: "allow-all", Subject: "*", Action: "tool:exec", Resource: "*", Effect: "allow", Priority: 1}
		e := gateExecutor(t, allowAll)
		if err := e.checkSkillPolicy(t.Context(), claims, "delete", false, ""); err != nil {
			t.Fatalf("builtin irreversible tool hit the external gate: %v", err)
		}
	})

	t.Run("live tier raises a communicating tool", func(t *testing.T) {
		t.Parallel()
		e := gateExecutor(t, wildcard)
		if err := e.checkSkillPolicy(t.Context(), claims, "house.temperature", false, types.RiskIrreversible); !errors.Is(err, ErrRequireConfirm) {
			t.Fatalf("dispatcher live tier did not force the ask: %v", err)
		}
	})
}
