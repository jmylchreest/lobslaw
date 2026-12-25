package config

import (
	"testing"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestMCPReadOnlyToolsValidation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		tools []string
		ok    bool
	}{
		{name: "names", tools: []string{"health", "repairs"}, ok: true},
		{name: "blank", tools: []string{""}},
		{name: "spaces", tools: []string{" health"}},
		{name: "repeated", tools: []string{"health", "health"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := MCPServerConfig{Command: "house-mcp", ReadOnlyTools: tc.tools}.Validate(false)
			if (err == nil) != tc.ok {
				t.Fatalf("Validate(%q) = %v, want ok=%v", tc.tools, err, tc.ok)
			}
		})
	}
}

// tool_risk only ever raises a tier, so reversible, an unknown tier and a
// name that hides a typo are all refused; communicating and irreversible pass.
func TestMCPToolRiskValidation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		risk map[string]types.RiskTier
		ok   bool
	}{
		{name: "irreversible", risk: map[string]types.RiskTier{"unlock_door": types.RiskIrreversible}, ok: true},
		{name: "communicating", risk: map[string]types.RiskTier{"notify": types.RiskCommunicating}, ok: true},
		{name: "reversible lowers nothing", risk: map[string]types.RiskTier{"status": types.RiskReversible}},
		{name: "unknown tier", risk: map[string]types.RiskTier{"status": types.RiskTier("bogus")}},
		{name: "blank name", risk: map[string]types.RiskTier{"": types.RiskIrreversible}},
		{name: "padded name", risk: map[string]types.RiskTier{" status": types.RiskIrreversible}},
		{name: "read-only and irreversible", risk: map[string]types.RiskTier{"temperature": types.RiskIrreversible}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := MCPServerConfig{Command: "house-mcp", ReadOnlyTools: []string{"temperature"}, ToolRisk: tc.risk}.Validate(false)
			if (err == nil) != tc.ok {
				t.Fatalf("Validate(tool_risk=%v) = %v, want ok=%v", tc.risk, err, tc.ok)
			}
		})
	}
}
