package main

import (
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// The irreversible gate asks unless an allow rule naming the tool comes before any deny or
// confirmation; the check must predict that from config, in the engine's order.
func TestDoctorIrreversibleMCPRules(t *testing.T) {
	t.Parallel()
	house := map[string]config.MCPServerConfig{"house": {ToolRisk: map[string]types.RiskTier{"unlock_door": types.RiskIrreversible}}}
	rule := func(id, subject, resource, effect string, priority int32) config.PolicyRuleConfig {
		return config.PolicyRuleConfig{ID: id, Subject: subject, Action: "tool:exec", Resource: resource, Effect: effect, Priority: priority}
	}
	wildcard := rule("allow-house", "*", "house.*", "allow", 20)
	for _, tc := range []struct {
		name    string
		servers map[string]config.MCPServerConfig
		rules   []config.PolicyRuleConfig
		want    []string
		avoid   []string
	}{
		{name: "no tool_risk", servers: map[string]config.MCPServerConfig{"house": {}}, want: []string{"no MCP tool marked irreversible"}},
		{name: "communicating is not irreversible", servers: map[string]config.MCPServerConfig{"house": {ToolRisk: map[string]types.RiskTier{"shout": types.RiskCommunicating}}},
			rules: []config.PolicyRuleConfig{wildcard}, want: []string{"no MCP tool marked irreversible"}},
		{name: "wildcard only", servers: house, rules: []config.PolicyRuleConfig{wildcard},
			want: []string{"house.unlock_door: asks on every call: only wildcard rule allow-house", "add an allow rule naming the tool"}},
		{name: "a rule naming it beneath the wildcard", servers: house, rules: []config.PolicyRuleConfig{wildcard, rule("allow-door", "", "house.unlock_door", "allow", 1)},
			want: []string{"no config rule makes one ask or refuse it"}},
		{name: "a deny between the wildcard and the rule naming it", servers: house,
			rules: []config.PolicyRuleConfig{wildcard, rule("deny-house", "*", "house.*", "deny", 10), rule("allow-door", "*", "house.unlock_door", "allow", 1)},
			want:  []string{"asks on every call: rule deny-house sits ahead of any rule naming the tool"}, avoid: []string{"denied"}},
		{name: "a confirmation between them", servers: house,
			rules: []config.PolicyRuleConfig{wildcard, rule("confirm-house", "*", "house.*", "require_confirmation", 10), rule("allow-door", "*", "house.unlock_door", "allow", 1)},
			want:  []string{"rule confirm-house sits ahead"}},
		{name: "a deny above the wildcard refuses", servers: house, rules: []config.PolicyRuleConfig{wildcard, rule("deny-door", "*", "house.unlock_door", "deny", 30)},
			want: []string{"house.unlock_door: denied by rule deny-door"}, avoid: []string{"asks on every call", "add an allow rule"}},
		{name: "a rule naming it for one role only", servers: house, rules: []config.PolicyRuleConfig{wildcard, rule("allow-admin", "role:admin", "house.unlock_door", "allow", 1)},
			want: []string{"only wildcard rule allow-house", "for some callers only, rule allow-admin may decide otherwise"}},
		{name: "only a rule for one scope matches", servers: house,
			rules: []config.PolicyRuleConfig{{ID: "allow-blue", Scope: "blue", Action: "tool:exec", Resource: "house.*", Effect: "allow", Priority: 20}},
			want:  []string{"house.unlock_door: depends on the caller: matched only by rule allow-blue,"}, avoid: []string{"no config rule makes one ask"}},
		{name: "rules for two scopes match", servers: house, rules: []config.PolicyRuleConfig{
			{ID: "allow-blue", Scope: "blue", Action: "tool:exec", Resource: "house.*", Effect: "allow", Priority: 20},
			{ID: "allow-red-exact", Scope: "red", Action: "tool:exec", Resource: "house.unlock_door", Effect: "allow", Priority: 10}},
			want: []string{"matched only by rules allow-blue, allow-red-exact, each for some callers only"}},
		{name: "only a rule for one role matches", servers: house, rules: []config.PolicyRuleConfig{rule("allow-admin", "role:admin", "house.*", "allow", 20)},
			want: []string{"depends on the caller: matched only by rule allow-admin,"}},
		{name: "a rule without an ID is never seeded", servers: house, rules: []config.PolicyRuleConfig{rule("", "*", "house.*", "allow", 20)},
			want: []string{"no config rule makes one ask or refuse it"}},
		{name: "an allow under another action", servers: house, rules: []config.PolicyRuleConfig{{ID: "allow-memory", Action: "memory:read", Resource: "*", Effect: "allow"}},
			want: []string{"no config rule makes one ask or refuse it"}},
		{name: "no rule at all is left to the default policy", servers: house, want: []string{"1 irreversible MCP tool(s); no config rule"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			detail, err := env(&config.Config{MCP: config.MCPConfig{Servers: tc.servers}, Policy: config.PolicyConfig{Rules: tc.rules}}).checkIrreversibleMCPRules()
			if err != nil {
				t.Fatalf("the check must never fail: %v", err)
			}
			for _, w := range tc.want {
				if !strings.Contains(detail, w) {
					t.Errorf("detail %q is missing %q", detail, w)
				}
			}
			for _, a := range tc.avoid {
				if strings.Contains(detail, a) {
					t.Errorf("detail %q must not contain %q", detail, a)
				}
			}
		})
	}
}
