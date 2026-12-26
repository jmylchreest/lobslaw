package main

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/jmylchreest/lobslaw/internal/audit"
	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/pkg/config"
)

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
		Dir:              dir,
		ProviderLabel:    "openrouter",
		ProviderEndpoint: "https://openrouter.ai/api/v1/chat/completions",
		ProviderModel:    "anthropic/claude-sonnet-4",
	}
	err := writeConfigTOML(path, ans,
		filepath.Join(dir, "data"), filepath.Join(dir, "audit"),
		filepath.Join(dir, "certs", "ca.pem"),
		filepath.Join(dir, "certs", "node.pem"),
		filepath.Join(dir, "certs", "node-key.pem"),
		"OPENROUTER_API_KEY")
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

func TestInitConfigOmitsRESTWithoutAuth(t *testing.T) {
	t.Parallel()
	_, path := renderInitConfig(t)
	cfg, err := config.Load(config.LoadOptions{Path: path, SkipEnv: true})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Gateway.Enabled {
		t.Fatal("init enabled the gateway without authentication")
	}
	for _, channel := range cfg.Gateway.Channels {
		if channel.Type == "rest" {
			t.Fatal("init enabled REST without authentication")
		}
	}
}

func TestRunInitAsymmetricAuth(t *testing.T) {
	for _, tc := range []struct {
		name, auth string
		wantErr    bool
	}{
		{"configured", "issuer = 'https://issuer.example'\njwks_url = 'https://issuer.example/jwks'", false},
		{"issuer only", "issuer = 'https://issuer.example'", true},
		{"jwks only", "jwks_url = 'https://issuer.example/jwks'", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var input struct {
				Auth struct {
					Issuer  string `toml:"issuer"`
					JWKSURL string `toml:"jwks_url"`
				} `toml:"auth"`
			}
			if _, err := toml.Decode("[auth]\n"+tc.auth, &input); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			err := runInit(initAnswers{Dir: dir, ProviderLabel: "fast", Auth: config.AuthConfig{Issuer: input.Auth.Issuer, JWKSURL: input.Auth.JWKSURL}})
			if tc.wantErr {
				if err == nil {
					t.Fatal("partial authentication configuration accepted")
				}
				if _, err := os.Stat(filepath.Join(dir, "config.toml")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("init wrote config despite invalid auth")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := config.Load(config.LoadOptions{Path: filepath.Join(dir, "config.toml"), SkipEnv: true})
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Auth.Issuer != "https://issuer.example" || cfg.Auth.JWKSURL != "https://issuer.example/jwks" || !cfg.Auth.RequireAuth || cfg.Auth.AllowHS256 || cfg.Auth.JWTSecretRef != "" {
				t.Fatalf("asymmetric authentication was not preserved: %+v", cfg.Auth)
			}
			if !cfg.Gateway.Enabled || len(cfg.Gateway.Channels) != 1 || cfg.Gateway.Channels[0].Type != "rest" || cfg.Gateway.UnknownUserScope != "" || cfg.Gateway.AllowRemoteAnonymous {
				t.Fatalf("unexpected gateway: %+v", cfg.Gateway)
			}
		})
	}
}

func TestInitAnonymousRESTFlag(t *testing.T) {
	if dir := os.Getenv("LOBSLAW_TEST_INIT_DIR"); dir != "" {
		args := []string{"--dir", dir, "--non-interactive", "--anonymous-rest"}
		if os.Getenv("LOBSLAW_TEST_AUTH") != "" {
			args = append(args, "--auth-issuer", "https://issuer.example", "--auth-jwks-url", "https://issuer.example/jwks")
		}
		lobslawInit(args)
		return
	}
	for _, tc := range []struct {
		name, auth string
		wantErr    bool
	}{
		{"explicit development", "", false},
		{"existing authentication", "issuer = 'https://issuer.example'\njwks_url = 'https://issuer.example/jwks'", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := filepath.Join(t.TempDir(), "auth.toml")
			if err := os.WriteFile(source, []byte("[auth]\n"+tc.auth), 0o600); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestInitAnonymousRESTFlag$")
			cmd.Env = append(os.Environ(), "LOBSLAW_TEST_INIT_DIR="+dir, "LOBSLAW_TEST_AUTH="+tc.auth, "LOBSLAW_CONFIG="+source,
				"LOBSLAW_INIT_PROVIDER_ENDPOINT=https://provider.example/v1", "LOBSLAW_INIT_PROVIDER_MODEL=test", "LOBSLAW_INIT_PROVIDER_API_KEY=test")
			output, err := cmd.CombinedOutput()
			if tc.wantErr {
				if err == nil || !strings.Contains(string(output), "conflicts with authentication") {
					t.Fatalf("expected auth conflict: err=%v output=%s", err, output)
				}
				if _, err := os.Stat(filepath.Join(dir, "config.toml")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("init wrote config despite auth conflict")
				}
				return
			}
			if err != nil {
				t.Fatalf("init: %v\n%s", err, output)
			}
			cfg, err := config.Load(config.LoadOptions{Path: filepath.Join(dir, "config.toml"), SkipEnv: true})
			if err != nil {
				t.Fatal(err)
			}
			if !cfg.Gateway.Enabled || len(cfg.Gateway.Channels) != 1 || cfg.Gateway.Channels[0].Type != "rest" || cfg.Gateway.AnonymousRESTScope != "public" || cfg.Gateway.UnknownUserScope != "" || cfg.Gateway.AllowRemoteAnonymous || cfg.Auth.RequireAuth || cfg.Auth.AllowHS256 || cfg.Auth.JWTSecretRef != "" {
				t.Fatalf("unexpected development config: %+v; auth=%+v", cfg.Gateway, cfg.Auth)
			}
		})
	}
}

func TestInitIgnoresDiscoveredConfig(t *testing.T) {
	broken := filepath.Join(t.TempDir(), "broken.toml")
	if err := os.WriteFile(broken, []byte("[broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOBSLAW_CONFIG", broken)
	t.Setenv("LOBSLAW__AUTH__ISSUER", "unrelated")
	if err := runInit(initAnswers{Dir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
}
func TestInitAuthFromEnv(t *testing.T) {
	t.Setenv("LOBSLAW_INIT_PROVIDER_ENDPOINT", "https://provider.example")
	t.Setenv("LOBSLAW_INIT_PROVIDER_MODEL", "test")
	t.Setenv("LOBSLAW_INIT_PROVIDER_API_KEY", "test")
	t.Setenv("LOBSLAW_INIT_AUTH_ISSUER", " https://issuer.example ")
	t.Setenv("LOBSLAW_INIT_AUTH_JWKS_URL", " https://issuer.example/jwks ")
	ans := initAnswers{Dir: t.TempDir()}
	if err := fillFromEnv(&ans); err != nil {
		t.Fatal(err)
	}
	if err := runInit(ans); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(config.LoadOptions{Path: filepath.Join(ans.Dir, "config.toml"), SkipEnv: true})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Auth.Issuer != "https://issuer.example" || cfg.Auth.JWKSURL != "https://issuer.example/jwks" {
		t.Fatalf("auth=%+v", cfg.Auth)
	}
}
