package main

import (
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// The irreversible gate asks on every call unless an allow rule names the tool exactly (issue #724).
func TestDoctorIrreversibleMCPRules(t *testing.T) {
	t.Parallel()
	wildcard := config.PolicyRuleConfig{ID: "allow-house", Action: "tool:exec", Resource: "house.*", Effect: "allow"}
	house := config.MCPServerConfig{ToolRisk: map[string]types.RiskTier{"unlock_door": types.RiskIrreversible}}
	cases := []struct {
		name    string
		servers map[string]config.MCPServerConfig
		rules   []config.PolicyRuleConfig
		want    []string
		avoid   []string
	}{
		{
			name:    "no tool_risk",
			servers: map[string]config.MCPServerConfig{"house": {}},
			want:    []string{"no MCP tool marked irreversible"},
			avoid:   []string{"asks on every call"},
		},
		{
			name:    "wildcard-only allow",
			servers: map[string]config.MCPServerConfig{"house": house},
			rules:   []config.PolicyRuleConfig{wildcard},
			want:    []string{"asks on every call", "house.unlock_door (rule allow-house)"},
			avoid:   []string{"none allowed only by a wildcard"},
		},
		{
			name:    "exact allow beside wildcard",
			servers: map[string]config.MCPServerConfig{"house": house},
			rules: []config.PolicyRuleConfig{wildcard,
				{ID: "allow-door", Action: "tool:exec", Resource: "house.unlock_door", Effect: "allow"}},
			want:  []string{"none allowed only by a wildcard"},
			avoid: []string{"asks on every call"},
		},
		{
			name:    "no rule at all is left to the default policy",
			servers: map[string]config.MCPServerConfig{"house": house},
			want:    []string{"1 irreversible MCP tool(s); none allowed only by a wildcard"},
			avoid:   []string{"asks on every call"},
		},
		{
			name:    "deny rule does not count as an allow",
			servers: map[string]config.MCPServerConfig{"house": house},
			rules: []config.PolicyRuleConfig{
				{ID: "deny-house", Action: "tool:exec", Resource: "house.*", Effect: "deny"}},
			avoid: []string{"asks on every call"},
		},
		{
			name:    "allow under another action does not count",
			servers: map[string]config.MCPServerConfig{"house": house},
			rules: []config.PolicyRuleConfig{
				{ID: "allow-memory", Action: "memory:read", Resource: "*", Effect: "allow"}},
			avoid: []string{"asks on every call"},
		},
		{
			name:    "communicating tier is not irreversible",
			servers: map[string]config.MCPServerConfig{"house": {ToolRisk: map[string]types.RiskTier{"shout": types.RiskCommunicating}}},
			want:    []string{"no MCP tool marked irreversible"},
			avoid:   []string{"asks on every call"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			detail, err := env(&config.Config{
				MCP:    config.MCPConfig{Servers: tc.servers},
				Policy: config.PolicyConfig{Rules: tc.rules},
			}).checkIrreversibleMCPRules()
			if err != nil {
				t.Fatalf("%s: check must never fail: %v", tc.name, err)
			}
			for _, w := range tc.want {
				if !strings.Contains(detail, w) {
					t.Errorf("%s: detail %q missing %q", tc.name, detail, w)
				}
			}
			for _, a := range tc.avoid {
				if strings.Contains(detail, a) {
					t.Errorf("%s: detail %q must not contain %q", tc.name, detail, a)
				}
			}
		})
	}
}
