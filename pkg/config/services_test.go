package config

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGatewayServicesLoadValidation(t *testing.T) {
	t.Setenv("LOBSLAW_TEST_SERVICE_TOKEN", strings.Repeat("a", MinServiceTokenBytes))
	t.Setenv("LOBSLAW_TEST_SHORT_TOKEN", "short")
	t.Setenv("LOBSLAW_TEST_EMPTY_TOKEN", "")
	t.Setenv("LOBSLAW_TEST_BLANK_TOKEN", strings.Repeat(" ", MinServiceTokenBytes))
	valid := `[[gateway.services]]
name = "ops-runner"
token_ref = "env:LOBSLAW_TEST_SERVICE_TOKEN"
may_post = ["worker"]
kinds = ["fyi", "task"]
`
	for _, tc := range []struct {
		name, text string
		valid      bool
	}{
		{name: "valid", text: valid, valid: true},
		{name: "duplicate name", text: valid + valid},
		{name: "unsafe name", text: strings.Replace(valid, "ops-runner", "ops:owner", 1)},
		{name: "empty name", text: strings.Replace(valid, "ops-runner", "", 1)},
		{name: "long name", text: strings.Replace(valid, "ops-runner", strings.Repeat("a", MaxServiceNameBytes+1), 1)},
		{name: "missing ref", text: strings.Replace(valid, "env:LOBSLAW_TEST_SERVICE_TOKEN", "", 1)},
		{name: "unresolved ref", text: strings.Replace(valid, "env:LOBSLAW_TEST_SERVICE_TOKEN", "file:/no/such/service-token", 1)},
		{name: "literal secret", text: strings.Replace(valid, "env:LOBSLAW_TEST_SERVICE_TOKEN", "private-literal-token-do-not-log", 1)},
		{name: "short secret", text: strings.Replace(valid, "LOBSLAW_TEST_SERVICE_TOKEN", "LOBSLAW_TEST_SHORT_TOKEN", 1)},
		{name: "empty secret", text: strings.Replace(valid, "LOBSLAW_TEST_SERVICE_TOKEN", "LOBSLAW_TEST_EMPTY_TOKEN", 1)},
		{name: "blank secret", text: strings.Replace(valid, "LOBSLAW_TEST_SERVICE_TOKEN", "LOBSLAW_TEST_BLANK_TOKEN", 1)},
		{name: "empty bots", text: strings.Replace(valid, `["worker"]`, `[]`, 1)},
		{name: "empty bot", text: strings.Replace(valid, `["worker"]`, `[""]`, 1)},
		{name: "wildcard bot", text: strings.Replace(valid, `["worker"]`, `["*"]`, 1)},
		{name: "empty kinds", text: strings.Replace(valid, `["fyi", "task"]`, `[]`, 1)},
		{name: "unknown kind", text: strings.Replace(valid, `"fyi"`, `"command"`, 1)},
		{name: "duplicate credential", text: valid + strings.Replace(valid, "ops-runner", "ci", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(tc.text), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(LoadOptions{Path: path, SkipEnv: true})
			if err == nil {
				_, err = ResolveGatewayServices(cfg.Gateway.Services, ResolveSecret)
			}
			if (err == nil) != tc.valid {
				t.Fatalf("load error = %v, valid = %v", err, tc.valid)
			}
			if err != nil && strings.Contains(err.Error(), "private-literal-token") {
				t.Fatal("validation leaked a credential")
			}
			if tc.valid && (len(cfg.Gateway.Services) != 1 || cfg.Gateway.Services[0].Name != "ops-runner") {
				t.Fatal("service was not decoded")
			}
		})
	}
}

func TestGatewayServiceFileSecret(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "token")
	token := strings.Repeat("s", MinServiceTokenBytes)
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	services, err := ResolveGatewayServices([]GatewayServiceConfig{{Name: "ci", TokenRef: "file:" + path, MayPost: []string{"worker"}, Kinds: []string{"fyi"}}}, ResolveSecret)
	if err != nil {
		t.Fatal(err)
	}
	if len(services) != 1 || services[0].TokenHash != sha256.Sum256([]byte(token)) {
		t.Fatal("file token was not hashed after resolution")
	}
}

func TestValidateGatewayServicesLeavesVaultRefsToTheNode(t *testing.T) {
	services := []GatewayServiceConfig{{Name: "ci", TokenRef: "bitwarden:ci-token", MayPost: []string{"worker"}, Kinds: []string{"fyi"}}}
	if err := ValidateGatewayServices(services); err != nil {
		t.Fatalf("vault ref refused at load: %v", err)
	}
	literal := []GatewayServiceConfig{{Name: "ci", TokenRef: "private-literal-token", MayPost: []string{"worker"}, Kinds: []string{"fyi"}}}
	if err := ValidateGatewayServices(literal); err == nil || strings.Contains(err.Error(), "private-literal") {
		t.Fatalf("literal token not refused cleanly at load: %v", err)
	}
	if _, err := ResolveGatewayServices(services, ResolveSecret); err == nil {
		t.Fatal("bootstrap resolver accepted a vault ref")
	}
}
