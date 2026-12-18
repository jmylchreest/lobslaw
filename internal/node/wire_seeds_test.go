package node

import (
	"context"
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/singleton"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/pkg/config"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestPolicyConfigSeedingAfterLeadershipTransfer(t *testing.T) {
	ctx := t.Context()
	nodes := shutdownCluster(t)
	leader, follower := nodes[0], nodes[1]
	leader.policySvc = policy.NewService(leader.raft)
	follower.policySvc = policy.NewService(follower.raft)
	follower.leaderGate = singleton.NewLeaderGate(follower.raft)
	follower.raft.SetLeadershipCallback(follower.leaderGate.Publish)

	policyRule := func(id, source, effect string) *pb.PolicyRule {
		return &pb.PolicyRule{
			Id: id, CreatedBy: source, Effect: effect,
			Subject: "user:alice", Action: "github:review", Resource: "*",
		}
	}
	old := policyRule("review", policy.RuleSourceConfig, "deny")
	omitted := policyRule("newer-config-only", policy.RuleSourceConfig, "allow")
	approval := policyRule("approval:manual", policy.ApprovalRulePrefix+"manual", "deny")
	manual := policyRule("manual-rule", "", "deny")
	for _, rule := range []*pb.PolicyRule{old, omitted, approval, manual} {
		if _, err := leader.policySvc.AddRule(ctx, &pb.AddRuleRequest{Rule: rule}); err != nil {
			t.Fatal(err)
		}
	}

	added := policyRule("new-review-rule", policy.RuleSourceConfig, "allow")
	updated := policyRule(old.Id, policy.RuleSourceConfig, "allow")
	for _, rule := range []*pb.PolicyRule{updated, approval, manual, added} {
		follower.cfg.Policy.Rules = append(follower.cfg.Policy.Rules, config.PolicyRuleConfig{
			ID: rule.Id, Subject: rule.Subject, Action: rule.Action, Resource: rule.Resource, Effect: "allow",
		})
	}
	if follower.raft.IsLeader() {
		t.Fatal("expected the seeder node to start as a follower")
	}
	if err := follower.seedDefaultPolicyRules(ctx); err != nil {
		t.Fatal(err)
	}
	follower.startPolicyConfigSeeding(ctx)
	if _, err := storedRule(leader, added.Id); !errors.Is(err, types.ErrNotFound) {
		t.Fatalf("rule before leadership transfer: got %v, want not found", err)
	}

	if err := leader.raft.Raft.LeadershipTransferToServer("shutdown-b", "shutdown-b").Error(); err != nil {
		t.Fatal(err)
	}
	waitForRoutineReplication(t, follower.raft.IsLeader)
	for _, n := range nodes {
		waitForRoutineReplication(t, func() bool {
			got, err := storedRule(n, added.Id)
			return err == nil && proto.Equal(got, added)
		})
		for _, want := range []*pb.PolicyRule{updated, omitted, approval, manual} {
			got, err := storedRule(n, want.Id)
			if err != nil || !proto.Equal(got, want) {
				t.Errorf("rule %q after leadership transfer: got %v, %v; want %v", want.Id, got, err, want)
			}
		}
	}
}

func riskSeedNode(t *testing.T, provider compute.LLMProvider) *Node {
	t.Helper()
	n := scheduledContextNode(t, provider)
	n.policySvc = policy.NewService(n.raft)
	n.toolRegistry.SetDisabled([]string{"disabled_*"})
	defs := []*types.ToolDef{
		tools.WriteToolDef(), tools.EditToolDef(), tools.ShellToolDef(),
		{Name: "notify", Path: compute.BuiltinScheme + "notify", RiskTier: types.RiskCommunicating},
		{Name: "disabled_write", Path: compute.BuiltinScheme + "disabled_write", RiskTier: types.RiskIrreversible},
		{Name: "oauth_revoke", Path: compute.BuiltinScheme + "oauth_revoke", RiskTier: types.RiskIrreversible},
		{Name: "external", Path: "/external", RiskTier: types.RiskIrreversible},
	}
	defs = append(defs, tools.StdlibToolDefs()...)
	defs = append(defs, tools.MemoryToolDefs()...)
	defs = append(defs, tools.BinariesToolDefs()...)
	for _, td := range defs {
		if err := n.toolRegistry.Register(td); err != nil {
			t.Fatal(err)
		}
	}
	n.cfg.Policy.Rules = []config.PolicyRuleConfig{{ID: "operator-write", Subject: "user:alice", Action: "tool:exec", Resource: "write_file", Effect: "allow", Priority: 2}}
	// An upgrade must replace the old allow and remove any stale stacked deny.
	seedRule(t, n.store, &pb.PolicyRule{Id: "lobslaw-builtin-write_file", Subject: "*", Action: "tool:exec", Resource: "write_file", Effect: "allow", Priority: 1})
	seedRule(t, n.store, &pb.PolicyRule{Id: "lobslaw-builtin-deny-write_file", Subject: "*", Action: "tool:exec", Resource: "write_file", Effect: "deny", Priority: 10})
	if err := n.seedDefaultPolicyRules(t.Context()); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestBuiltinRiskSeeds(t *testing.T) {
	n := riskSeedNode(t, compute.NewMockProvider())
	engine := n.policySvc.Engine()
	t.Run("tier defaults and exceptions", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			want types.Effect
		}{
			{name: "write_file", want: types.EffectRequireConfirmation},
			{name: "edit_file", want: types.EffectRequireConfirmation},
			{name: "memory_forget", want: types.EffectRequireConfirmation},
			{name: "binary_install", want: types.EffectRequireConfirmation},
			{name: "read_file", want: types.EffectAllow},
			{name: "notify", want: types.EffectAllow},
			{name: "shell_command", want: types.EffectAllow},
			{name: "oauth_revoke", want: types.EffectDeny},
			{name: "disabled_write", want: types.EffectDeny},
			{name: "external", want: types.EffectDeny},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got, err := engine.Evaluate(t.Context(), &types.Claims{UserID: "bob"}, "tool:exec", tc.name)
				if err != nil || got.Effect != tc.want {
					t.Fatalf("effect = %+v, %v; want %s", got, err, tc.want)
				}
			})
		}
	})
	t.Run("operator overrides only its subject", func(t *testing.T) {
		for _, user := range []string{"alice", "bob"} {
			want := types.EffectRequireConfirmation
			if user == "alice" {
				want = types.EffectAllow
			}
			got, err := engine.Evaluate(t.Context(), &types.Claims{UserID: user}, "tool:exec", "write_file")
			if err != nil || got.Effect != want {
				t.Errorf("%s: effect = %+v, %v; want %s", user, got, err, want)
			}
		}
	})
	t.Run("introspection shows one confirmation seed without a deny", func(t *testing.T) {
		res, err := n.policySvc.SyncRules(t.Context(), &pb.SyncRulesRequest{})
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, r := range res.Rules {
			if r.Resource != "write_file" {
				continue
			}
			if r.Effect == "deny" {
				t.Errorf("introspection contains a stacked deny: %v", r)
			}
			if r.CreatedBy != policy.RuleSourceSeed {
				continue
			}
			count++
			if r.Effect != "require_confirmation" || r.Priority != 1 || r.Subject != "*" {
				t.Errorf("misleading seed: %v", r)
			}
		}
		if count != 1 {
			t.Errorf("write_file seeds = %d, want 1", count)
		}
	})
}

func TestScheduledSeedConfirmationReturnsError(t *testing.T) {
	for _, name := range []string{"schedule", "commitment"} {
		t.Run(name, func(t *testing.T) {
			provider := compute.NewMockProvider(compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "write", Name: "write_file", Arguments: `{}`}}}, compute.MockResponse{Content: "done"})
			n := riskSeedNode(t, provider)
			calls := 0
			if err := n.builtinsRegistry.Register("write_file", func(context.Context, map[string]string) ([]byte, int, error) {
				calls++
				return []byte("written"), 0, nil
			}); err != nil {
				t.Fatal(err)
			}
			var err error
			if name == "schedule" {
				err = n.runTaskAsAgentTurn(t.Context(), &pb.ScheduledTaskRecord{Id: "routine", Owner: "user:bob", Params: map[string]string{"prompt": "write a file"}})
			} else {
				err = n.runCommitmentAsAgentTurn(t.Context(), &pb.AgentCommitment{Id: "reminder", Owner: "user:bob", Reason: "write a file"})
			}
			if err == nil || !strings.Contains(err.Error(), "requires interactive approval") || !strings.Contains(err.Error(), "lobslaw-builtin-write_file") {
				t.Errorf("missing approval failure: %v", err)
			}
			if calls != 0 || len(provider.Calls()) != 1 {
				t.Errorf("pending call executed or retried: executions=%d provider calls=%d", calls, len(provider.Calls()))
			}
		})
	}
}

func TestGitHubWriteSeedDefersOnlyBuiltinApproval(t *testing.T) {
	for _, name := range []string{"github_comment", "github_review", "github_merge"} {
		t.Run(name, func(t *testing.T) {
			def := &types.ToolDef{Name: name, Path: compute.BuiltinScheme + name, RiskTier: types.RiskIrreversible}
			if got := seedEffect(def); got != "allow" {
				t.Fatalf("builtin seed %s", got)
			}
			def.Path = "/operator/external"
			if got := seedEffect(def); got != "require_confirmation" {
				t.Fatalf("external borrowed builtin gate: %s", got)
			}
		})
	}
}
