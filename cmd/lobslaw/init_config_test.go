package main

import (
	"bufio"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/audit"
	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestInitWizardWritesMultipleModelsVaultsAndAuthenticatedHob(t *testing.T) {
	t.Parallel()
	answers := strings.Join([]string{
		"3", "", "my-tool-capable-anthropic-model", "4", "op://Personal/Anthropic/credential", "y",
		"1", "", "vendor/model-with-tools", "3", "OpenRouter account", "y",
		"1", "", "vendor/another-model", "3", "OpenRouter account", "y",
		"4", "", "local-tools-model", "n",
		`Ada "the assistant"`, "y", "https://identity.example.test", "https://identity.example.test/jwks.json", "alice@identity.example.test",
	}, "\n")
	ans := initAnswers{Dir: filepath.Join(t.TempDir(), "Hob's home")}
	wizard := initWizard{in: bufio.NewScanner(strings.NewReader(answers)), out: io.Discard}
	if err := wizard.collect(&ans); err != nil {
		t.Fatal(err)
	}
	if err := runInit(ans, false); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(config.LoadOptions{Path: filepath.Join(ans.Dir, "config.toml"), SkipEnv: true})
	if err != nil {
		t.Fatal(err)
	}
	providers := cfg.Compute.Providers
	if len(providers) != 4 || providers[0].Driver != compute.DriverAnthropic || providers[0].APIKeyRef != "op:Personal/Anthropic/credential" ||
		providers[1].APIKeyRef != "bw:OpenRouter account" || providers[2].Label != "openrouter-2" ||
		providers[3].TrustTier != types.TrustLocal || providers[3].APIKeyRef != "" {
		t.Fatalf("unexpected generated model configuration: %+v", providers)
	}
	if len(cfg.Secrets.Providers) != 2 || cfg.Secrets.Providers[0].Driver != "onepassword" || cfg.Secrets.Providers[1].Driver != "bitwarden" {
		t.Fatalf("unexpected vaults: %+v", cfg.Secrets.Providers)
	}
	if !cfg.UIWeb.Enabled || !cfg.UIWeb.Hearth || !cfg.ComputeTeams.Enabled || !cfg.Auth.RequireAuth ||
		cfg.Auth.JWKSURL != "https://identity.example.test/jwks.json" || len(cfg.Users) != 1 || len(cfg.Users[0].Roles) != 0 ||
		len(cfg.Users[0].Channels) != 1 || cfg.Users[0].Channels[0].Address != "alice@identity.example.test" {
		t.Fatal("Hob must use normal authenticated owner enrolment")
	}
	if cfg.Cluster.DataDir != filepath.Join(ans.Dir, "data") || len(cfg.Security.EgressAllowRanges) != 0 {
		t.Fatal("generated config changed the data directory or opened loopback egress")
	}
	envPath := filepath.Join(ans.Dir, ".env")
	raw, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "LOBSLAW_MEMORY_KEY=") || strings.Contains(string(raw), "Anthropic") || strings.Contains(string(raw), "OpenRouter") {
		t.Fatalf("unexpected .env contents: %d bytes", len(raw))
	}
}

func TestInitWizardRejectsIncompleteSetup(t *testing.T) {
	t.Parallel()
	wizard := initWizard{in: bufio.NewScanner(strings.NewReader("1\n\n")), out: io.Discard}
	if err := wizard.collect(&initAnswers{}); err == nil {
		t.Fatal("expected incomplete setup to fail")
	}
}

func TestRunInitDoesNotReplaceMemoryKeyForExistingData(t *testing.T) {
	t.Parallel()
	ans := initAnswers{Dir: t.TempDir()}
	if err := runInit(ans, false); err != nil {
		t.Fatal(err)
	}
	envPath := filepath.Join(ans.Dir, ".env")
	first, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ans.Dir, "data", "existing.db"), []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runInit(ans, true); err == nil {
		t.Fatal("--force replaced an existing node setup")
	}
	after, err := os.ReadFile(envPath)
	if err != nil || !slices.Equal(first, after) {
		t.Fatalf("existing memory key changed: %v", err)
	}
}

func TestInitNonInteractiveSecretReferenceAndLegacyKey(t *testing.T) {
	t.Setenv("LOBSLAW_INIT_PROVIDER_LABEL", "my-model")
	t.Setenv("LOBSLAW_INIT_PROVIDER_ENDPOINT", "https://model.example.test/v1")
	t.Setenv("LOBSLAW_INIT_PROVIDER_MODEL", "test-model")
	t.Setenv("LOBSLAW_INIT_PROVIDER_API_KEY_REF", "env:MODEL_SECRET")
	t.Setenv("LOBSLAW_INIT_PROVIDER_API_KEY", "")
	var ans initAnswers
	if err := fillFromEnv(&ans); err != nil || ans.Providers[0].APIKeyRef != "env:MODEL_SECRET" || ans.Hob != nil {
		t.Fatalf("non-interactive reference: %v", err)
	}
	t.Setenv("LOBSLAW_INIT_PROVIDER_API_KEY_REF", "")
	t.Setenv("LOBSLAW_INIT_PROVIDER_API_KEY", `fixture \ " # $value`)
	if err := fillFromEnv(&ans); err != nil || ans.Providers[0].APIKeyRef != "env:LOBSLAW_MY_MODEL_API_KEY" {
		t.Fatalf("non-interactive legacy key: %v", err)
	}
	path := filepath.Join(t.TempDir(), ".env")
	if err := writeInitEnv(path, "fixture-memory-key", ans); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOBSLAW_MY_MODEL_API_KEY", "")
	if err := os.Unsetenv("LOBSLAW_MY_MODEL_API_KEY"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOBSLAW_MEMORY_KEY", "fixture-memory-key")
	if err := config.LoadDotenv(path); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("LOBSLAW_MY_MODEL_API_KEY") != ans.LegacyKey {
		t.Fatal("legacy key did not round-trip through .env")
	}
}

// Explicit generated settings must not freeze old copies of runtime defaults.
func TestInitConfigUsesRuntimeNumericDefaults(t *testing.T) {
	t.Parallel()
	_, path := renderInitConfig(t)
	cfg, err := config.Load(config.LoadOptions{Path: path, SkipEnv: true})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Compute.Limits.MaxToolCallsPerTurn != compute.DefaultMaxToolCallsPerTurn {
		t.Errorf("tool-call limit = %d, want %d", cfg.Compute.Limits.MaxToolCallsPerTurn, compute.DefaultMaxToolCallsPerTurn)
	}
	if cfg.Gateway.ConfirmationTimeout != gateway.DefaultPromptTTL {
		t.Errorf("confirmation timeout = %s, want %s", cfg.Gateway.ConfirmationTimeout, gateway.DefaultPromptTTL)
	}
	if cfg.Audit.Local.MaxSizeMB != audit.DefaultMaxSizeMB || cfg.Audit.Local.MaxFiles != audit.DefaultMaxFiles {
		t.Errorf("audit rotation = %d MB/%d files, want %d/%d", cfg.Audit.Local.MaxSizeMB, cfg.Audit.Local.MaxFiles, audit.DefaultMaxSizeMB, audit.DefaultMaxFiles)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, deprecated := range []string{"[compute.budgets]", "max_spend_usd_per_turn", "max_egress_bytes_per_turn"} {
		if strings.Contains(string(raw), deprecated) {
			t.Errorf("generated config contains deprecated setting %q", deprecated)
		}
	}
}

// renderInitConfig writes the template the way lobslaw init does.
func renderInitConfig(t *testing.T) (dir, path string) {
	t.Helper()
	dir = t.TempDir()
	path = filepath.Join(dir, "config.toml")
	ans := initAnswers{
		Dir: dir,
		Providers: []config.ProviderConfig{{
			Label: "openrouter", Endpoint: "https://openrouter.ai/api/v1/chat/completions",
			Model: "anthropic/claude-sonnet-4", APIKeyRef: "env:OPENROUTER_API_KEY", TrustTier: types.TrustPublic,
		}},
	}
	err := writeConfigTOML(path, ans,
		filepath.Join(dir, "data"), filepath.Join(dir, "audit"),
		filepath.Join(dir, "certs", "ca.pem"),
		filepath.Join(dir, "certs", "node.pem"),
		filepath.Join(dir, "certs", "node-key.pem"))
	if err != nil {
		t.Fatalf("writeConfigTOML: %v", err)
	}
	return dir, path
}

// The config `lobslaw init` generates has to load. It is the first
// thing a new operator runs and the last thing anyone re-reads, so
// template drift shows up as a broken first-run rather than as a
// failing test — unless there is a test.
func TestInitConfigLoads(t *testing.T) {
	t.Parallel()
	_, path := renderInitConfig(t)

	cfg, err := config.Load(config.LoadOptions{Path: path, SkipEnv: true})
	if err != nil {
		raw, _ := os.ReadFile(path)
		t.Fatalf("the generated config does not load: %v\n\n%s", err, raw)
	}
	if !cfg.Compute.Enabled || !cfg.Memory.Enabled {
		t.Error("the generated config should enable compute and memory")
	}
}

// disabled_tools is written out rather than left implicit, so an
// operator can see the posture they are running and change it. That
// only holds if it survives a round trip as an EXPLICIT value: nil
// would mean the template said nothing and the compiled-in default is
// doing the work invisibly, which is the thing this exists to stop.
//
// Asserted against tools.DefaultDisabledTools rather than a literal.
// The literal version of this test passed while debug_* was added to
// the default and the template was not, which is the whole failure it
// was supposed to catch: a fresh `lobslaw init` would have written a
// config that silently switched a family back on. A test that pins the
// template to itself only proves the template has not changed.
func TestInitConfigStatesTheToolPostureExplicitly(t *testing.T) {
	t.Parallel()
	_, path := renderInitConfig(t)

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	quoted := make([]string, 0, len(tools.DefaultDisabledTools))
	for _, p := range tools.DefaultDisabledTools {
		quoted = append(quoted, strconv.Quote(p))
	}
	want := "disabled_tools = [" + strings.Join(quoted, ", ") + "]"
	if !strings.Contains(string(raw), want) {
		t.Errorf("the generated config should state the compiled-in default verbatim;\nwant the line: %s", want)
	}

	cfg, err := config.Load(config.LoadOptions{Path: path, SkipEnv: true})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Compute.DisabledTools == nil {
		t.Fatal("disabled_tools round-tripped as nil; the operator's choice was lost")
	}
	if got := *cfg.Compute.DisabledTools; !slices.Equal(got, tools.DefaultDisabledTools) {
		t.Errorf("disabled_tools = %v, want %v (the compiled-in default)", got, tools.DefaultDisabledTools)
	}
}

// The distinction the pointer exists for, exercised through the real
// loader rather than asserted in a comment.
func TestDisabledToolsDistinguishesAbsentFromEmpty(t *testing.T) {
	t.Parallel()
	base := `
[memory]
enabled = true
[memory.encryption]
key_ref = "env:LOBSLAW_MEMORY_KEY"
[memory.snapshot]
target = "storage:local-snapshots"
[storage]
enabled = true
[[storage.mounts]]
label = "local-snapshots"
type = "local"
path = "/tmp/lobslaw-test-snapshots"
[compute]
enabled = true
`
	cases := []struct {
		name  string
		extra string
		want  *[]string
	}{
		{"absent", "", nil},
		{"empty", "disabled_tools = []\n", &[]string{}},
		{"set", "disabled_tools = [\"remote_*\"]\n", &[]string{"remote_*"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(base+tc.extra), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.Load(config.LoadOptions{Path: path, SkipEnv: true})
			if err != nil {
				t.Fatalf("load: %v", err)
			}
			got := cfg.Compute.DisabledTools
			switch {
			case tc.want == nil && got != nil:
				t.Errorf("an absent key should stay nil so the default applies, got %v", *got)
			case tc.want != nil && got == nil:
				t.Error("an explicit key round-tripped as nil; the default would silently win")
			case tc.want != nil && got != nil && len(*got) != len(*tc.want):
				t.Errorf("disabled_tools = %v, want %v", *got, *tc.want)
			}
		})
	}
}

// The ports in the generated config must be the compiled-in ones.
//
// Same failure as disabled_tools, one layer down: the template used to
// spell 7443 and 8443 itself, so changing either constant would have
// left `lobslaw init` writing a config that pointed at the old port
// while the binary listened on the new one — a node that starts, looks
// healthy, and is unreachable.
//
// Parsed through the real loader rather than string-matched, because
// what matters is the value an operator's node ends up with, not the
// characters in the file.
func TestInitConfigUsesTheCompiledInPorts(t *testing.T) {
	t.Parallel()
	_, path := renderInitConfig(t)

	cfg, err := config.Load(config.LoadOptions{Path: path, SkipEnv: true})
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	_, port, err := net.SplitHostPort(cfg.Cluster.ListenAddr)
	if err != nil {
		t.Fatalf("generated listen_addr %q is not host:port: %v", cfg.Cluster.ListenAddr, err)
	}
	_, wantPort, err := net.SplitHostPort(config.DefaultClusterListenAddr)
	if err != nil {
		t.Fatalf("DefaultClusterListenAddr %q is not host:port: %v", config.DefaultClusterListenAddr, err)
	}
	if port != wantPort {
		t.Errorf("generated cluster port = %s, want %s (config.DefaultClusterListenAddr)", port, wantPort)
	}

	if cfg.Gateway.HTTPPort != config.DefaultGatewayHTTPPort {
		t.Errorf("generated http_port = %d, want %d (config.DefaultGatewayHTTPPort)",
			cfg.Gateway.HTTPPort, config.DefaultGatewayHTTPPort)
	}
}
