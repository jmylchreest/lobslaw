package node

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/commandrisk"
	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// Role clients carry their wired tier; a local-only turn degrades below TrustLocal.

func localOnlyCtx(t *testing.T) context.Context {
	t.Helper()
	return turn.WithRestrictions(t.Context(), &pb.WorkRestrictions{LocalOnly: true})
}

// roleNodes builds a Node like wireLLMProviders does, one tier per role, with counting providers.
func roleNodes(t *testing.T, tier types.TrustTier) (*Node, *compute.MockProvider, *compute.MockProvider) {
	t.Helper()
	preflight := compute.NewMockProvider(compute.MockResponse{Content: `{"complexity": 10, "domains": []}`})
	risk := compute.NewMockProvider(compute.MockResponse{Content: `{"tier": "deletes", "confidence": "high"}`})
	n := &Node{
		cfg: Config{
			Compute: config.ComputeConfig{
				Roles: config.RolesConfig{
					Preflight:   config.RoleConfig{Provider: "preflight"},
					CommandRisk: config.RoleConfig{Provider: "risk"},
				},
				Providers: []config.ProviderConfig{
					{Label: "preflight", Model: "m", TrustTier: tier},
					{Label: "risk", Model: "m", TrustTier: tier},
				},
			},
		},
		log:         slog.New(slog.DiscardHandler),
		llmProvider: preflight,
	}
	rm, err := compute.NewRoleMap(preflight, map[compute.Role]compute.LLMProvider{
		compute.RolePreflight:   preflight,
		compute.RoleCommandRisk: risk,
	})
	if err != nil {
		t.Fatal(err)
	}
	n.roleMap = rm
	return n, preflight, risk
}

func TestWiredPreflightJudgeCannotSeeALocalOnlyTurn(t *testing.T) {
	t.Parallel()
	n, preflight, _ := roleNodes(t, types.TrustPublic)
	judge := n.newJudge()
	if judge == nil {
		t.Fatal("newJudge returned nil with a preflight role configured")
	}
	judge.Judge(localOnlyCtx(t), "read my notes", "")
	if calls := len(preflight.Calls()); calls != 0 {
		t.Errorf("preflight judge called %d time(s) under local-only at TrustPublic; content left the host", calls)
	}

	local, localPreflight, _ := roleNodes(t, types.TrustLocal)
	localJudge := local.newJudge()
	localJudge.Judge(localOnlyCtx(t), "read my notes", "")
	if calls := len(localPreflight.Calls()); calls != 1 {
		t.Errorf("calls = %d; a TrustLocal judge must still serve a local-only turn", calls)
	}
}

func TestWiredRiskJudgeIsFailClosedUnderLocalOnly(t *testing.T) {
	t.Parallel()
	n, _, risk := roleNodes(t, types.TrustPublic)
	n.cfg.Compute.ShellApproval.VerdictTrust = "resolve_unknown"
	judge := n.newRiskJudge()
	if judge == nil {
		t.Fatal("newRiskJudge returned nil with a command_risk role configured")
	}
	static := commandrisk.RiskVerdict{Labels: commandrisk.L(commandrisk.LabelWrites)}
	got := compute.AdjudicateWith(localOnlyCtx(t), static, "rm -rf ./build", judge)
	if calls := len(risk.Calls()); calls != 0 {
		t.Errorf("risk judge called %d time(s) under local-only at TrustPublic; the command left the host", calls)
	}
	if got.FromModel || !commandrisk.HasLabel(got.Labels, commandrisk.LabelWrites) {
		t.Errorf("got %+v; the static verdict must stand unjudged", got)
	}

	localN, _, localRisk := roleNodes(t, types.TrustLocal)
	localN.cfg.Compute.ShellApproval.VerdictTrust = "resolve_unknown"
	localJudge := localN.newRiskJudge()
	got = compute.AdjudicateWith(localOnlyCtx(t), commandrisk.RiskVerdict{Labels: commandrisk.L(commandrisk.LabelUnreadable)}, "rm -rf ./build", localJudge)
	if calls := len(localRisk.Calls()); calls != 1 {
		t.Errorf("calls = %d; a TrustLocal risk judge must still serve a local-only turn", calls)
	}
	if !got.FromModel {
		t.Errorf("got %+v; the local judge's answer should stand", got)
	}
}

func TestWiredBareProviderTrustFollowsMainRole(t *testing.T) {
	for _, tc := range []struct {
		name        string
		first, main types.TrustTier
		override    bool
		injected    bool
		allowed     bool
	}{
		{name: "default local", first: types.TrustLocal, allowed: true},
		{name: "injected client cannot borrow local tier", first: types.TrustLocal, injected: true},
		{name: "public override of local", first: types.TrustLocal, main: types.TrustPublic, override: true},
		{name: "local override of public", first: types.TrustPublic, main: types.TrustLocal, override: true, allowed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := compute.NewMockProvider(compute.MockResponse{Content: "first"})
			main := compute.NewMockProvider(compute.MockResponse{Content: "main"})
			n := &Node{store: crossOwnerTestStore(t), log: slog.New(slog.DiscardHandler), llmProvider: first, toolRegistry: tools.NewRegistry()}
			n.cfg.Compute.Providers = []config.ProviderConfig{{Label: "first", TrustTier: tc.first}, {Label: "main", TrustTier: tc.main}}
			if tc.override {
				n.cfg.Compute.Roles.Main.Provider = "main"
			}
			if tc.injected {
				n.cfg.LLMProvider = first
			}
			if err := n.wireRoleMap(map[string]compute.LLMProvider{"first": first, "main": main}); err != nil {
				t.Fatal(err)
			}
			if err := n.wireAgent(nil); err != nil {
				t.Fatal(err)
			}
			budget, err := compute.NewTurnBudget(compute.BudgetCaps{})
			if err != nil {
				t.Fatal(err)
			}
			resp, err := n.agent.RunToolCallLoop(t.Context(), compute.ProcessMessageRequest{Message: "private", SystemPrompt: "test", RoutingFloor: types.TrustLocal, Budget: budget, Claims: &types.Claims{UserID: "alice"}})
			if !tc.allowed {
				if _, ok := errors.AsType[*compute.ErrBelowTrustFloor](err); !ok || first.CallCount() != 0 || main.CallCount() != 0 {
					t.Fatalf("public main override borrowed the first provider's tier: first=%d main=%d err=%v", first.CallCount(), main.CallCount(), err)
				}
				return
			}
			want, firstCalls, mainCalls := "first", 1, 0
			if tc.override {
				want, firstCalls, mainCalls = "main", 0, 1
			}
			if err != nil || resp == nil || resp.Reply != want || first.CallCount() != firstCalls || main.CallCount() != mainCalls {
				t.Fatalf("local main provider lost its tier: first=%d main=%d resp=%+v err=%v", first.CallCount(), main.CallCount(), resp, err)
			}
		})
	}
}
