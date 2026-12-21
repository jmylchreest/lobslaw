package config

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestComputeTeamsTimeouts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, settings, invalidKey string
		ask, work                  time.Duration
	}{
		{name: "defaults", ask: DefaultTeamAskTimeout, work: DefaultTeamWorkTimeout},
		{name: "custom", settings: "ask_timeout = \"12m\"\nwork_timeout = \"25m\"", ask: 12 * time.Minute, work: 25 * time.Minute},
		{name: "bounds", settings: "ask_timeout = \"1s\"\nwork_timeout = \"1h\"", ask: time.Second, work: time.Hour},
		{name: "zero uses defaults", settings: "ask_timeout = \"0s\"\nwork_timeout = \"0s\"", ask: DefaultTeamAskTimeout, work: DefaultTeamWorkTimeout},
		{name: "negative", settings: "ask_timeout = \"-1s\"", invalidKey: "ask_timeout"},
		{name: "too short", settings: "work_timeout = \"999ms\"", invalidKey: "work_timeout"},
		{name: "too long", settings: "work_timeout = \"61m\"", invalidKey: "work_timeout"},
		{name: "malformed", settings: "ask_timeout = \"later\"", invalidKey: "ask_timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Load(LoadOptions{Path: writeTempConfig(t, "[compute-teams]\n"+tc.settings), SkipEnv: true})
			if tc.invalidKey != "" {
				if !errors.Is(err, types.ErrInvalidConfig) || !strings.Contains(err.Error(), tc.invalidKey) {
					t.Fatalf("expected config error for %s, got %v", tc.invalidKey, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.ComputeTeams.AskTimeout != tc.ask || cfg.ComputeTeams.WorkTimeout != tc.work {
				t.Fatalf("timeouts = %s and %s, want %s and %s", cfg.ComputeTeams.AskTimeout, cfg.ComputeTeams.WorkTimeout, tc.ask, tc.work)
			}
		})
	}
}

const miniConfig = `
[memory]
enabled = true

[storage]
enabled = true

[memory.encryption]
key_ref = "env:LOBSLAW_TEST_MEMORY_KEY"

[memory.snapshot]
target = "storage:r2-backup"

[[compute.providers]]
label = "fast"
endpoint = "https://api.openrouter.ai/api/v1"
model = "meta/llama-3.1-8b"
api_key_ref = "env:OPENROUTER_API_KEY_LOBSLAW"
trust_tier = "public"

[compute.budgets]
max_tool_calls_per_turn = 30
max_spend_usd_per_turn = 0.50
max_egress_bytes_per_turn = 10000000

[audit.local]
enabled = true
path = "/var/lobslaw/audit/audit.jsonl"
max_size_mb = 100
max_files = 10
`

func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}
	return path
}

func TestLoadPolicyRulesRevision(t *testing.T) {
	t.Parallel()
	path := writeTempConfig(t, "[policy]\nrules_revision = 2\nadopt_unstamped = true\n")
	cfg, err := Load(LoadOptions{Path: path, SkipEnv: true})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Policy.RulesRevision != 2 || !cfg.Policy.AdoptUnstamped {
		t.Errorf("policy config = %+v", cfg.Policy)
	}

	path = writeTempConfig(t, "[policy]\nrules_revision = -1\n")
	_, err = Load(LoadOptions{Path: path, SkipEnv: true})
	if !errors.Is(err, types.ErrInvalidConfig) || !strings.Contains(err.Error(), "policy.rules_revision") {
		t.Errorf("want invalid policy.rules_revision error, got %v", err)
	}
}

func TestLoadFromExplicitPath(t *testing.T) {
	t.Parallel()
	path := writeTempConfig(t, miniConfig)

	cfg, err := Load(LoadOptions{Path: path, SkipEnv: true})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	// Path / Dir are the hook for downstream code (sandbox policy_dir
	// resolution) to locate sibling files without introducing a
	// parallel env-var chain.
	if cfg.Path() != path {
		t.Errorf("Path() = %q, want %q", cfg.Path(), path)
	}
	if cfg.Dir() == "" {
		t.Error("Dir() should be non-empty when Path() is set")
	}

	if !cfg.Memory.Enabled {
		t.Error("Memory.Enabled should be true")
	}
	if cfg.Memory.Snapshot.Target != "storage:r2-backup" {
		t.Errorf("Snapshot.Target = %q", cfg.Memory.Snapshot.Target)
	}
	if len(cfg.Compute.Providers) != 1 {
		t.Fatalf("want 1 provider, got %d", len(cfg.Compute.Providers))
	}
	if cfg.Compute.Providers[0].TrustTier != types.TrustPublic {
		t.Errorf("Provider[0].TrustTier = %q, want public", cfg.Compute.Providers[0].TrustTier)
	}
	if cfg.Compute.Budgets.MaxToolCallsPerTurn != 30 {
		t.Errorf("Budgets.MaxToolCallsPerTurn = %d, want 30", cfg.Compute.Budgets.MaxToolCallsPerTurn)
	}
	if !cfg.Audit.Local.Enabled {
		t.Error("Audit.Local.Enabled should be true")
	}
}

func TestLoadEnvOverride(t *testing.T) {
	path := writeTempConfig(t, miniConfig)

	t.Setenv("LOBSLAW__MEMORY__ENCRYPTION__KEY_REF", "env:OVERRIDDEN_KEY")

	cfg, err := Load(LoadOptions{Path: path})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.Memory.Encryption.KeyRef != "env:OVERRIDDEN_KEY" {
		t.Errorf("Memory.Encryption.KeyRef = %q, want env:OVERRIDDEN_KEY", cfg.Memory.Encryption.KeyRef)
	}
}

func TestLoadMissingExplicitPath(t *testing.T) {
	t.Parallel()
	_, err := Load(LoadOptions{Path: "/nonexistent/path/config.toml", SkipEnv: true})
	if err == nil {
		t.Fatal("expected error for missing explicit path")
	}
	if !errors.Is(err, types.ErrInvalidConfig) {
		t.Errorf("error = %v, want wraps ErrInvalidConfig", err)
	}
}

func TestLoadMissingMemoryKeyRef(t *testing.T) {
	t.Parallel()
	const cfgText = `
[memory]
enabled = true

[storage]
enabled = true
# memory.encryption.key_ref intentionally missing
`
	path := writeTempConfig(t, cfgText)
	_, err := Load(LoadOptions{Path: path, SkipEnv: true})
	if err == nil {
		t.Fatal("expected error when memory is enabled without key_ref")
	}
	if !errors.Is(err, types.ErrInvalidConfig) {
		t.Errorf("err = %v, want wraps ErrInvalidConfig", err)
	}
}

func TestLoadMemoryDisabledNoKeyRefOK(t *testing.T) {
	t.Parallel()
	const cfgText = `
[memory]
enabled = false
`
	path := writeTempConfig(t, cfgText)
	if _, err := Load(LoadOptions{Path: path, SkipEnv: true}); err != nil {
		t.Errorf("memory disabled should not require key_ref, got %v", err)
	}
}

func TestLoadNoFileEnvOnly(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("LOBSLAW__MEMORY__ENCRYPTION__KEY_REF", "env:ENV_ONLY_KEY")

	cfg, err := Load(LoadOptions{})
	if err != nil {
		t.Fatalf("Load without config file should succeed: %v", err)
	}
	if cfg.Memory.Encryption.KeyRef != "env:ENV_ONLY_KEY" {
		t.Errorf("Memory.Encryption.KeyRef = %q, want env:ENV_ONLY_KEY (env-only load failed)", cfg.Memory.Encryption.KeyRef)
	}
	// Path()/Dir() should be empty when Load ran env-only — downstream
	// discovery code uses this as the "fall back to CWD" signal.
	if cfg.Path() != "" {
		t.Errorf("env-only Load: Path() should be empty, got %q", cfg.Path())
	}
	if cfg.Dir() != "" {
		t.Errorf("env-only Load: Dir() should be empty, got %q", cfg.Dir())
	}
}

// TestLoadDoesNotFallBackToEtc guards the container-first posture:
// /etc/lobslaw/config.toml was removed from the fallback chain per
// the deployment model (containers use CWD or mounted volumes; dev
// uses CWD or $XDG_CONFIG_HOME). A config at /etc is no longer
// findable by default — ensures we don't regress if someone adds it
// back.
func TestLoadDoesNotFallBackToEtc(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	// Point $HOME / $XDG_CONFIG_HOME somewhere without a config so
	// only a hypothetical /etc/lobslaw/config.toml could match.
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)

	cfg, err := Load(LoadOptions{})
	if err != nil {
		t.Fatalf("Load should succeed with no findable config: %v", err)
	}
	if cfg.Path() != "" {
		t.Errorf("/etc/lobslaw should NOT be in the fallback chain; resolved to %q", cfg.Path())
	}
}

func TestValidateContextConfigRejectsNegatives(t *testing.T) {
	t.Parallel()
	c := &Config{Compute: ComputeConfig{Context: ContextConfig{TailTokens: new(-1)}}}
	if err := c.Validate(); err == nil {
		t.Error("negative tail_tokens should fail validation")
	}
}

// A summary bigger than the verbatim budget crowds out the recent
// exchange it was supposed to make room for.
func TestValidateContextConfigRejectsOversizedSummary(t *testing.T) {
	t.Parallel()
	c := &Config{Compute: ComputeConfig{Context: ContextConfig{
		TailTokens:              new(1000),
		CompactMaxSummaryTokens: new(2000),
	}}}
	err := c.Validate()
	if err == nil {
		t.Fatal("summary larger than the tail budget should fail validation")
	}
	if !strings.Contains(err.Error(), "crowds out") {
		t.Errorf("error should explain why: %v", err)
	}
}

func TestValidateContextConfigAcceptsSaneValues(t *testing.T) {
	t.Parallel()
	c := &Config{Compute: ComputeConfig{Context: ContextConfig{
		TailTokens:              new(4000),
		CompactMaxSummaryTokens: new(600),
		CompactKeepMessages:     new(40),
	}}}
	if err := c.Validate(); err != nil {
		t.Errorf("sane config rejected: %v", err)
	}
}

// Explicit 0 disables a bound; it must not be mistaken for negative.
func TestValidateContextConfigAllowsExplicitZero(t *testing.T) {
	t.Parallel()
	c := &Config{Compute: ComputeConfig{Context: ContextConfig{
		TailTokens:             new(0),
		HistoryToolResultBytes: new(0),
	}}}
	if err := c.Validate(); err != nil {
		t.Errorf("explicit zero should be allowed as 'disabled': %v", err)
	}
}

func TestValidateRejectsNegativeContextWindowSettings(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]*Config{
		"context_tokens":          {Compute: ComputeConfig{Providers: []ProviderConfig{{Label: "p", ContextTokens: -1}}}},
		"response_reserve_tokens": {Compute: ComputeConfig{Context: ContextConfig{ResponseReserveTokens: new(-1)}}},
	} {
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("negative %s: got %v", name, err)
		}
	}
}

// A typo in queue_mode silently became "serial" in the parser. Serial
// is the safe mode, so nothing breaks — which is the problem: an
// operator who asked for "debounce " and got serialisation would have
// no signal at all. Validation makes it loud at boot.
func TestValidateRejectsUnknownQueueMode(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"", "serial", "latest", "debounce", "off"} {
		if err := validateQueueMode(ok); err != nil {
			t.Errorf("queue_mode %q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"Serial", "debounce ", "debounce_ms", "true", "none"} {
		if err := validateQueueMode(bad); err == nil {
			t.Errorf("queue_mode %q accepted; a typo must not silently become serial", bad)
		}
	}
}

func TestLoadFeatureEnvironmentSections(t *testing.T) {
	path := writeTempConfig(t, "[compute-teams]\nenabled = false\n[ui-web]\nenabled = false\n[auth]\nrequire_auth = true\n")
	t.Setenv("LOBSLAW__COMPUTE_TEAMS__ENABLED", "true")
	t.Setenv("LOBSLAW__UI_WEB__ENABLED", "true")
	t.Setenv("LOBSLAW__UI_WEB__PUBLIC_URL", "https://assistant.example.com")
	t.Setenv("LOBSLAW__SELF_LEARNING__MODE", "propose")
	cfg, err := Load(LoadOptions{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.ComputeTeams.Enabled || !cfg.UIWeb.Enabled {
		t.Fatalf("environment features ignored: teams=%v ui=%v", cfg.ComputeTeams.Enabled, cfg.UIWeb.Enabled)
	}
	if cfg.UIWeb.PublicURL != "https://assistant.example.com" {
		t.Fatalf("public_url = %q", cfg.UIWeb.PublicURL)
	}
	if cfg.SelfLearning.Mode != "propose" {
		t.Fatalf("underscore section changed: %v", cfg.SelfLearning.Mode)
	}
	t.Setenv("LOBSLAW__AUTH__REQUIRE_AUTH", "false")
	if _, err := Load(LoadOptions{Path: path}); err == nil {
		t.Fatal("environment-enabled console bypassed authentication validation")
	}
}

func TestLoadFeatureEnvironmentSectionAliases(t *testing.T) {
	path := writeTempConfig(t, "[auth]\nrequire_auth = true\n")
	t.Setenv("LOBSLAW__UI-WEB__ENABLED", "true")
	cfg, err := Load(LoadOptions{Path: path})
	if err != nil || !cfg.UIWeb.Enabled {
		t.Fatalf("literal section spelling: cfg=%v err=%v", cfg, err)
	}
	t.Setenv("LOBSLAW__UI_WEB__ENABLED", "false")
	if _, err := Load(LoadOptions{Path: path}); !errors.Is(err, types.ErrInvalidConfig) {
		t.Fatalf("conflicting aliases not rejected: %v", err)
	}
	cfg, err = Load(LoadOptions{Path: path, SkipEnv: true})
	if err != nil || cfg.UIWeb.Enabled {
		t.Fatalf("SkipEnv did not ignore aliases: cfg=%v err=%v", cfg, err)
	}
}

func TestProviderMaxConcurrent(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		setting string
		limit   int
		invalid bool
	}{
		{name: "unset"},
		{name: "unlimited", setting: "max_concurrent = 0\n"},
		{name: "limited", setting: "max_concurrent = 1\n", limit: 1},
		{name: "negative", setting: "max_concurrent = -1\n", invalid: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			input := strings.Replace(miniConfig, "label = \"fast\"\n", "label = \"fast\"\n"+tt.setting, 1)
			cfg, err := Load(LoadOptions{Path: writeTempConfig(t, input), SkipEnv: true})
			if tt.invalid {
				if !errors.Is(err, types.ErrInvalidConfig) || !strings.Contains(err.Error(), "max_concurrent") {
					t.Fatalf("error = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Compute.Providers[0].MaxConcurrent != tt.limit {
				t.Fatalf("max_concurrent = %d, want %d", cfg.Compute.Providers[0].MaxConcurrent, tt.limit)
			}
		})
	}
}

// A misspelt requirement would require nothing, so it fails load.
func TestLoadValidatesSandboxRequire(t *testing.T) {
	path := writeTempConfig(t, "[sandbox]\nrequire = [\"landlock\", \"seccomp\", \"no_new_privs\", \"netns\", \"user_namespaces\"]\n")
	cfg, err := Load(LoadOptions{Path: path, SkipEnv: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Sandbox.Require) != 5 {
		t.Fatalf("require = %v", cfg.Sandbox.Require)
	}
	bad := writeTempConfig(t, "[sandbox]\nrequire = [\"landlok\"]\n")
	if _, err := Load(LoadOptions{Path: bad, SkipEnv: true}); !errors.Is(err, types.ErrInvalidConfig) || !strings.Contains(err.Error(), "landlok") {
		t.Fatalf("unknown mechanism: %v", err)
	}
	t.Setenv("LOBSLAW__SANDBOX__REQUIRE", "landlock,seccomp")
	cfg, err = Load(LoadOptions{Path: writeTempConfig(t, "")})
	if err != nil || !slices.Equal(cfg.Sandbox.Require, []string{"landlock", "seccomp"}) {
		t.Fatalf("env form: %v, %v", cfg, err)
	}
}

func TestValidateRejectsTheAnonymousUserID(t *testing.T) {
	t.Parallel()
	for _, id := range []string{types.AnonymousUserID, " anon "} {
		cfg := &Config{Users: []UserConfig{{ID: id}}}
		if err := cfg.Validate(); !errors.Is(err, types.ErrInvalidConfig) {
			t.Fatalf("[[user]] id %q: err=%v, want ErrInvalidConfig", id, err)
		}
	}
	for _, id := range []string{types.AnonymousUserID} {
		alias := &Config{Identity: IdentityConfig{Aliases: map[string]string{"tg-1": id}}}
		if err := alias.Validate(); !errors.Is(err, types.ErrInvalidConfig) {
			t.Fatalf("alias onto reserved id %q: err=%v, want ErrInvalidConfig", id, err)
		}
	}
	if err := (&Config{Users: []UserConfig{{ID: "alice"}}}).Validate(); err != nil {
		t.Fatalf("ordinary user id rejected: %v", err)
	}
}
