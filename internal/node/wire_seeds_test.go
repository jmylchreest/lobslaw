package node

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/raft"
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
	nodes := policySeedCluster(t)
	leader, newer, equal := nodes[0], nodes[1], nodes[2]

	old := testPolicyRule("review", policy.RuleSourceConfig, "allow", 1)
	omitted := testPolicyRule("omitted-rule", policy.RuleSourceConfig, "allow", 1)
	approval := testPolicyRule("approval:manual", policy.ApprovalRulePrefix+"manual", "allow", 0)
	manual := testPolicyRule("manual-rule", "", "allow", 0)
	putPolicyRules(t, leader, old, omitted, approval, manual)

	updated := testPolicyRule(old.Id, policy.RuleSourceConfig, "deny", 2)
	added := testPolicyRule("new-review-rule", policy.RuleSourceConfig, "deny", 2)
	configurePolicyRules(newer, 2, updated, approval, manual, added)
	logs := &lockedBuffer{}
	newer.log = slog.New(slog.NewTextHandler(logs, nil))
	if err := newer.seedDefaultPolicyRules(t.Context()); err != nil {
		t.Fatal(err)
	}
	newer.startPolicyConfigSeeding(t.Context(), 0)
	assertPolicyRuleMissing(t, leader, added.Id)

	transferPolicyLeadership(t, leader, newer, "shutdown-b")
	waitForPolicyRules(t, nodes, updated, added, omitted, approval, manual)
	warning := `level=WARN msg="unstamped rule shares an id with config; set policy.adopt_unstamped to adopt" ids=[manual-rule]`
	waitForRoutineReplication(t, func() bool { return strings.Contains(logs.String(), warning) })

	// The next leader has the same revision and omits the rule stamped at 2.
	// Enable adoption here to exercise both provenance decisions on acquisition.
	marker := testPolicyRule("equal-revision-new-rule", policy.RuleSourceConfig, "deny", 2)
	configurePolicyRules(equal, 2, updated, approval, manual, marker)
	equal.cfg.Policy.AdoptUnstamped = true
	adoptionLogs := &lockedBuffer{}
	equal.log = slog.New(slog.NewTextHandler(adoptionLogs, nil))
	equal.startPolicyConfigSeeding(t.Context(), 0)
	transferPolicyLeadership(t, newer, equal, "shutdown-c")

	adopted := testPolicyRule(manual.Id, policy.RuleSourceConfig, "deny", 2)
	waitForPolicyRules(t, nodes, marker, updated, added, adopted, approval)
	if !strings.Contains(adoptionLogs.String(), `level=INFO msg="policy: adopted unstamped rule" id=manual-rule rules_revision=2`) {
		t.Errorf("missing adoption log: %s", adoptionLogs.String())
	}
	// Give an acquisition-time reconciliation pass time to run after the last seed.
	for deadline := time.Now().Add(150 * time.Millisecond); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		for _, n := range nodes {
			got, err := storedRule(n, added.Id)
			if err != nil || !proto.Equal(got, added) {
				t.Fatalf("equal revision deleted %q: got %v, %v", added.Id, got, err)
			}
		}
	}
}

func TestPolicyConfigSeedingTransferBackKeepsNewerRule(t *testing.T) {
	nodes := policySeedCluster(t)
	newer, older := nodes[0], nodes[1]
	deny := testPolicyRule("review", policy.RuleSourceConfig, "deny", 2)
	allow := testPolicyRule(deny.Id, policy.RuleSourceConfig, "allow", 1)
	olderOnly := testPolicyRule("older-only", policy.RuleSourceConfig, "allow", 1)
	configurePolicyRules(newer, 2, deny)
	configurePolicyRules(older, 1, olderOnly, allow)
	if err := newer.seedDefaultPolicyRules(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitForPolicyRules(t, nodes, deny)
	newer.startPolicyConfigSeeding(t.Context(), newer.raft.Raft.CurrentTerm())

	logs := &lockedBuffer{}
	older.log = slog.New(slog.NewTextHandler(logs, nil))
	older.startPolicyConfigSeeding(t.Context(), 0)
	transferPolicyLeadership(t, newer, older, "shutdown-b")
	warning := `level=WARN msg="config older than cluster; not seeding policy rules" rules_revision=1 cluster_revision=2`
	waitForRoutineReplication(t, func() bool { return strings.Contains(logs.String(), warning) })
	if strings.Count(logs.String(), warning) != 1 {
		t.Errorf("wanted one stale-config warning: %s", logs.String())
	}
	for _, n := range nodes {
		assertPolicyRuleMissing(t, n, olderOnly.Id)
		got, err := storedRule(n, deny.Id)
		if err != nil || !proto.Equal(got, deny) {
			t.Fatalf("older leader changed rule: got %v, %v; want %v", got, err, deny)
		}
	}
	transferPolicyLeadership(t, older, newer, "shutdown-a")
	waitForPolicyRules(t, nodes, deny)
}

func TestPolicyConfigSeedingUnsetRevisionSkipsAcquisition(t *testing.T) {
	nodes := policySeedCluster(t)
	leader, follower := nodes[0], nodes[1]
	rule := testPolicyRule("review", policy.RuleSourceConfig, "allow", 0)
	configurePolicyRules(follower, 0, rule)
	logs := &lockedBuffer{}
	follower.log = slog.New(slog.NewTextHandler(logs, nil))
	follower.startPolicyConfigSeeding(t.Context(), 0)
	if !strings.Contains(logs.String(), `level=INFO msg="policy: set policy.rules_revision to enable seeding on leadership changes"`) {
		t.Errorf("missing revision hint: %s", logs.String())
	}
	transferPolicyLeadership(t, leader, follower, "shutdown-b")
	for deadline := time.Now().Add(150 * time.Millisecond); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		assertPolicyRuleMissing(t, follower, rule.Id)
	}
	// The same configuration still seeds on the leader's startup path.
	if err := follower.seedDefaultPolicyRules(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitForPolicyRules(t, nodes, rule)
}

func TestPolicyConfigStartupReconciliationChecksRevision(t *testing.T) {
	nodes := policySeedCluster(t)
	leader := nodes[0]
	kept := testPolicyRule("kept-rule", policy.RuleSourceConfig, "deny", 2)
	omitted := testPolicyRule("omitted-rule", policy.RuleSourceConfig, "deny", 2)
	putPolicyRules(t, leader, kept, omitted)
	configurePolicyRules(leader, 1, kept)
	if err := leader.seedDefaultPolicyRules(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitForPolicyRules(t, nodes, kept, omitted)

	leader.cfg.Policy.RulesRevision = 2
	if err := leader.seedDefaultPolicyRules(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		waitForRoutineReplication(t, func() bool {
			_, err := storedRule(n, omitted.Id)
			return errors.Is(err, types.ErrNotFound)
		})
	}
	waitForPolicyRules(t, nodes, kept)
}

func TestPolicyConfigStartupKeepsUnstampedBuiltinID(t *testing.T) {
	n := scheduledContextNode(t, compute.NewMockProvider())
	n.policySvc = policy.NewService(n.raft)
	if err := n.toolRegistry.Register(tools.WriteToolDef()); err != nil {
		t.Fatal(err)
	}
	manual := testPolicyRule("lobslaw-builtin-write_file", "", "allow", 0)
	putPolicyRules(t, n, manual)
	configurePolicyRules(n, 2, manual)
	logs := &lockedBuffer{}
	n.log = slog.New(slog.NewTextHandler(logs, nil))

	if err := n.seedDefaultPolicyRules(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitForPolicyRules(t, []*Node{n}, manual)
	if !strings.Contains(logs.String(), "ids=[lobslaw-builtin-write_file]") {
		t.Errorf("missing collision warning: %s", logs.String())
	}

	n.cfg.Policy.AdoptUnstamped = true
	if err := n.seedDefaultPolicyRules(t.Context()); err != nil {
		t.Fatal(err)
	}
	adopted := testPolicyRule(manual.Id, policy.RuleSourceConfig, "deny", 2)
	waitForPolicyRules(t, []*Node{n}, adopted)
}

func policySeedCluster(t *testing.T) []*Node {
	t.Helper()
	nodes := shutdownCluster(t)
	for _, n := range nodes {
		n.policySvc = policy.NewService(n.raft)
		n.toolRegistry = tools.NewRegistry()
		n.leaderGate = singleton.NewLeaderGate(n.raft)
		n.raft.SetLeadershipCallback(n.leaderGate.Publish)
	}
	return nodes
}

func testPolicyRule(id, source, effect string, revision uint64) *pb.PolicyRule {
	return &pb.PolicyRule{
		Id: id, CreatedBy: source, Effect: effect, ConfigRevision: revision,
		Subject: "user:alice", Action: "github:review", Resource: "*",
	}
}

func configurePolicyRules(n *Node, revision int64, rules ...*pb.PolicyRule) {
	n.cfg.Policy.RulesRevision = revision
	for _, rule := range rules {
		effect := rule.Effect
		if rule.CreatedBy != policy.RuleSourceConfig {
			effect = "deny"
		}
		n.cfg.Policy.Rules = append(n.cfg.Policy.Rules, config.PolicyRuleConfig{
			ID: rule.Id, Subject: rule.Subject, Action: rule.Action, Resource: rule.Resource, Effect: effect,
		})
	}
}

func putPolicyRules(t *testing.T, n *Node, rules ...*pb.PolicyRule) {
	t.Helper()
	for _, rule := range rules {
		if _, err := n.policySvc.AddRule(t.Context(), &pb.AddRuleRequest{Rule: rule}); err != nil {
			t.Fatal(err)
		}
	}
}

func transferPolicyLeadership(t *testing.T, from, to *Node, id string) {
	t.Helper()
	if err := from.raft.Raft.LeadershipTransferToServer(raft.ServerID(id), raft.ServerAddress(id)).Error(); err != nil {
		t.Fatal(err)
	}
	waitForRoutineReplication(t, to.raft.IsLeader)
}

func waitForPolicyRules(t *testing.T, nodes []*Node, rules ...*pb.PolicyRule) {
	t.Helper()
	for _, n := range nodes {
		waitForRoutineReplication(t, func() bool {
			for _, want := range rules {
				got, err := storedRule(n, want.Id)
				if err != nil || !proto.Equal(got, want) {
					return false
				}
			}
			return true
		})
	}
}

func assertPolicyRuleMissing(t *testing.T, n *Node, id string) {
	t.Helper()
	if _, err := storedRule(n, id); !errors.Is(err, types.ErrNotFound) {
		t.Fatalf("rule %q: got %v, want not found", id, err)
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
