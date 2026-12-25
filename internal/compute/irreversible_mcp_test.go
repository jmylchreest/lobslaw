package compute

import (
	"errors"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/turn"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// gateExecutor wires an executor whose only policy rules are the ones a
// test declares, so a wildcard allow is the only thing between an
// irreversible tool and the user. Default rules evaluate in declaration
// order, so a narrower rule must be listed ahead of the wildcard it
// overrides.
func gateExecutor(t *testing.T, rules ...types.PolicyRule) *Executor {
	t.Helper()
	e, _ := gateExecutorWithStore(t, rules...)
	return e
}

// gateExecutorWithStore also returns the store, so a test can add operator and minted rules,
// which the engine orders by priority.
func gateExecutorWithStore(t *testing.T, rules ...types.PolicyRule) (*Executor, *memory.Store) {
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
	store := newMemoryStoreForTest(t)
	eng := policy.NewEngine(store, nil)
	eng.SetDefaults(rules)
	return NewExecutor(reg, eng, nil, ExecutorConfig{}, nil), store
}

// "Always" mints an exact allow at priority 1; it must take effect beneath the documented
// priority-20 wildcard, and must never let the tool past a deny.
func TestIrreversibleMCPMintedGrantBeneathAWildcard(t *testing.T) {
	t.Parallel()
	claims := &types.Claims{UserID: "alice"}
	wildcard := &lobslawv1.PolicyRule{Id: "allow-house", Subject: "*", Action: "tool:exec", Resource: "house.*", Effect: "allow", Priority: 20}
	minted := &lobslawv1.PolicyRule{Id: policy.ApprovalRulePrefix + "p1", Subject: "user:alice", Action: "tool:exec", Resource: "house.unlock_door", Effect: "allow", Priority: 1}
	for _, tc := range []struct {
		name        string
		rules       []*lobslawv1.PolicyRule
		want        error
		alwaysWorks bool
	}{
		{name: "wildcard alone asks and offers always", rules: []*lobslawv1.PolicyRule{wildcard}, want: ErrRequireConfirm, alwaysWorks: true},
		{name: "minted grant beneath the wildcard runs", rules: []*lobslawv1.PolicyRule{wildcard, minted}},
		{name: "deny above everything refuses", want: ErrPolicyDenied, rules: []*lobslawv1.PolicyRule{wildcard, minted,
			{Id: "deny-unlock", Subject: "*", Action: "tool:exec", Resource: "house.unlock_door", Effect: "deny", Priority: 30}}},
		{name: "deny between the wildcard and the grant asks without always", want: ErrRequireConfirm, rules: []*lobslawv1.PolicyRule{wildcard, minted,
			{Id: "deny-house", Subject: "*", Action: "tool:exec", Resource: "house.*", Effect: "deny", Priority: 10}}},
		{name: "confirmation between the wildcard and the grant asks without always", want: ErrRequireConfirm, rules: []*lobslawv1.PolicyRule{wildcard,
			{Id: "confirm-house", Subject: "*", Action: "tool:exec", Resource: "house.*", Effect: "require_confirmation", Priority: 10}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, store := gateExecutorWithStore(t)
			for _, r := range tc.rules {
				seedRuleForTest(t, store, r)
			}
			err := e.checkSkillPolicy(t.Context(), claims, "house.unlock_door", false, "")
			if (tc.want == nil && err != nil) || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Fatalf("checkSkillPolicy = %v, want %v", err, tc.want)
			}
			if !errors.Is(err, ErrRequireConfirm) {
				return
			}
			// A conversation approval always works here, so the prompt stays grantable;
			// this node also says whether a saved "always" grant would stop the asking.
			if _, _, grantable, _ := confirmationOperation(err, "house.unlock_door"); !grantable {
				t.Fatal("prompt withheld scoped approvals")
			}
			if withheld := alwaysWithheld(err); withheld == tc.alwaysWorks {
				t.Fatalf("always withheld = %v, want %v", withheld, !tc.alwaysWorks)
			}
		})
	}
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

// A gateway on another node renders the prompt, so the executing node's finding must survive the wire.
func TestAlwaysWithheldCrossesTheTurnWire(t *testing.T) {
	t.Parallel()
	for _, withheld := range []bool{false, true} {
		got := responseFromProto(responseToProto(&turn.Response{NeedsConfirmation: true, ConfirmationGrantable: true, ConfirmationAlwaysWithheld: withheld}))
		if got.ConfirmationAlwaysWithheld != withheld || !got.ConfirmationGrantable {
			t.Fatalf("withheld %v came back as %+v", withheld, got)
		}
	}
}

// An operator's confirmation rule asks for any tool; "always" saves a priority-1 exact allow, so
// it is offered only where that allow would come first, and then it does stop the asking.
func TestStoredConfirmationOffersAlwaysOnlyWhenTheGrantWouldWin(t *testing.T) {
	t.Parallel()
	claims := &types.Claims{UserID: "alice"}
	minted := &lobslawv1.PolicyRule{Id: policy.ApprovalRulePrefix + "p1", Subject: "user:alice", Action: "tool:exec", Resource: "write_file", Effect: "allow", Priority: policy.ApprovalRulePriority}
	for _, tc := range []struct {
		name     string
		priority int32
		withheld bool
	}{{name: "rule above the grant", priority: 20, withheld: true}, {name: "rule beneath the grant", priority: 0, withheld: false}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, store := gateExecutorWithStore(t)
			seedRuleForTest(t, store, &lobslawv1.PolicyRule{Id: "confirm-writes", Subject: "*", Action: "tool:exec", Resource: "write_file", Effect: "require_confirmation", Priority: tc.priority})
			err := e.PolicyAllow(t.Context(), claims, "tool:exec", "write_file")
			if !errors.Is(err, ErrRequireConfirm) {
				t.Fatalf("PolicyAllow = %v, want a confirmation", err)
			}
			if _, _, grantable, _ := confirmationOperation(err, "write_file"); !grantable {
				t.Fatal("prompt withheld scoped approvals")
			}
			if got := alwaysWithheld(err); got != tc.withheld {
				t.Fatalf("always withheld = %v, want %v", got, tc.withheld)
			}
			seedRuleForTest(t, store, minted)
			err = e.PolicyAllow(t.Context(), claims, "tool:exec", "write_file")
			if stops := err == nil; stops == tc.withheld {
				t.Fatalf("after saving always the call returned %v; withheld was %v", err, tc.withheld)
			}
		})
	}
}
