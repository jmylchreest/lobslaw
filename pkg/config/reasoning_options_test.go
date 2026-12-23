package config

import "testing"

func TestProviderReasoningOptions(t *testing.T) {
	for _, tc := range []struct {
		name, settings string
		thinking       *bool
	}{
		{name: "unset"},
		{name: "false", settings: "enable_thinking = false", thinking: new(false)},
		{name: "true", settings: "enable_thinking = true", thinking: new(true)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Load(LoadOptions{Path: writeTempConfig(t, `[[compute.providers]]
label = "local"
endpoint = "http://localhost:8080/v1"
model = "qwen"
trust_tier = "local"
reasoning_effort = "low"
`+tc.settings), SkipEnv: true})
			if err != nil {
				t.Fatal(err)
			}
			p := cfg.Compute.Providers[0]
			if p.ReasoningEffort != "low" {
				t.Errorf("effort = %q", p.ReasoningEffort)
			}
			if tc.thinking == nil {
				if p.EnableThinking != nil {
					t.Fatal("unset thinking must remain nil")
				}
			} else if p.EnableThinking == nil || *p.EnableThinking != *tc.thinking {
				t.Fatal("thinking value was lost")
			}
		})
	}
}
