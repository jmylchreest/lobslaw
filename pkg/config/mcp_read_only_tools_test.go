package config

import "testing"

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
