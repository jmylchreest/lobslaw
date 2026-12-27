package node

import (
	"context"
	"log/slog"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/commandrisk"
	"github.com/jmylchreest/lobslaw/internal/compute"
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
