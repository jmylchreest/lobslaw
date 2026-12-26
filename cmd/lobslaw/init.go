package main

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/jmylchreest/lobslaw/internal/audit"
	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/soul"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	"github.com/jmylchreest/lobslaw/pkg/mtls"
)

// dispatchInit handles `lobslaw init`. Returns true if handled.
func dispatchInit(args []string) bool {
	idx := findSubcmd(args, "init")
	if idx < 0 {
		return false
	}
	lobslawInit(args[idx+1:])
	return true
}

// initAnswers bundles the values the init flow collects, either from
// stdin or from env vars in non-interactive mode.
type initAnswers struct {
	Dir              string
	ProviderLabel    string
	ProviderEndpoint string
	ProviderModel    string
	ProviderAPIKey   string
	SoulName         string
	SoulPreset       string
	AnonymousREST    bool
	Auth             config.AuthConfig
}

func lobslawInit(args []string) {
	fs := newFlagSet("init", flag.ExitOnError)
	dir := fs.String("dir", defaultInitDir(), "where to write config.toml, .env, SOUL.md, certs/")
	nonInteractive := fs.Bool("non-interactive", envOr("LOBSLAW_NONINTERACTIVE", "") != "", "skip prompts; read values from LOBSLAW_INIT_* env vars")
	force := fs.Bool("force", false, "overwrite existing files in --dir")
	authIssuer := fs.String("auth-issuer", "", "existing JWT issuer for REST authentication")
	authJWKSURL := fs.String("auth-jwks-url", "", "existing asymmetric JWT JWKS endpoint")
	anonymousREST := fs.Bool("anonymous-rest", false, "enable anonymous REST development access from loopback only")
	_ = fs.Parse(args)

	// Collect answers.
	ans := initAnswers{Dir: *dir, AnonymousREST: *anonymousREST}
	if *nonInteractive {
		if err := fillFromEnv(&ans); err != nil {
			exitWith(fmt.Sprintf("init --non-interactive: %v", err))
		}
	} else {
		if err := fillFromStdin(&ans); err != nil {
			exitWith(fmt.Sprintf("init: %v", err))
		}
	}

	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "auth-issuer":
			ans.Auth.Issuer = *authIssuer
		case "auth-jwks-url":
			ans.Auth.JWKSURL = *authJWKSURL
		}
	})

	// Abort before clobbering, unless --force.
	if !*force {
		if existing := existingInitFiles(ans.Dir); len(existing) > 0 {
			exitWith(fmt.Sprintf("init: %s already exist; pass --force to overwrite", strings.Join(existing, ", ")))
		}
	}

	if err := runInit(ans); err != nil {
		exitWith(fmt.Sprintf("init: %v", err))
	}

	fmt.Printf("lobslaw configured in %s\n", ans.Dir)
	fmt.Printf("next steps:\n")
	fmt.Printf("  1. review %s\n", filepath.Join(ans.Dir, "config.toml"))
	fmt.Printf("  2. export $(grep -v '^#' %s | xargs)   # load secrets from .env\n", filepath.Join(ans.Dir, ".env"))
	fmt.Printf("  3. LOBSLAW_CONFIG=%s lobslaw\n", filepath.Join(ans.Dir, "config.toml"))
	fmt.Printf("  (or: lobslaw doctor --config %s   to verify)\n", filepath.Join(ans.Dir, "config.toml"))
}

// defaultInitDir resolves the default output dir: $XDG_CONFIG_HOME/
// lobslaw, falling back to $HOME/.config/lobslaw, then ./lobslaw.
func defaultInitDir() string {
	if v := os.Getenv("XDG_CONFIG_HOME"); v != "" {
		return filepath.Join(v, "lobslaw")
	}
	if v := os.Getenv("HOME"); v != "" {
		return filepath.Join(v, ".config", "lobslaw")
	}
	return "./lobslaw"
}

// existingInitFiles returns any init-managed files that already
// exist in dir. Used to gate --force.
func existingInitFiles(dir string) []string {
	var out []string
	for _, name := range []string{"config.toml", ".env", "SOUL.md"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			out = append(out, name)
		}
	}
	return out
}

// fillFromStdin runs the interactive prompt flow. Readline-style:
// one question per line, ENTER accepts default. Detects non-TTY
// stdin and errors with an actionable message so container users
// know to pass --non-interactive or set LOBSLAW_NONINTERACTIVE=1.
func fillFromStdin(ans *initAnswers) error {
	fi, err := os.Stdin.Stat()
	if err == nil && (fi.Mode()&os.ModeCharDevice) == 0 {
		return fmt.Errorf("stdin is not a TTY; pass --non-interactive + LOBSLAW_INIT_* env vars, or run with `docker exec -it` / `kubectl exec -it`")
	}

	r := bufio.NewReader(os.Stdin)
	fmt.Println("lobslaw init — set up a fresh single-node configuration.")
	fmt.Println()

	ans.ProviderLabel = prompt(r, "provider label (internal name)", "fast")
	ans.ProviderEndpoint = prompt(r, "provider endpoint URL", "https://openrouter.ai/api/v1")
	ans.ProviderModel = prompt(r, "provider model", "meta-llama/llama-3.1-8b-instruct")
	ans.ProviderAPIKey = promptSecret(r, "provider API key (stored in .env, chmod 0600)")
	ans.SoulName = prompt(r, "assistant display name", soul.DefaultName)
	preset, err := promptSoulPreset(r, os.Stdout)
	ans.SoulPreset = preset
	return err
}

func promptSoulPreset(r *bufio.Reader, out io.Writer) (string, error) {
	var menu strings.Builder
	menu.WriteString("\nHow should your assistant sound? Examples for “Did the upload work?”\n")
	for _, preset := range soul.VoicePresets() {
		fmt.Fprintf(&menu, "  %s (%s): %s\n", preset.Label, preset.ID, preset.Preview)
	}
	fmt.Fprintf(&menu, "Voice [%s]: ", soul.DefaultVoicePreset)
	if _, err := io.WriteString(out, menu.String()); err != nil {
		return "", fmt.Errorf("write voice choices: %w", err)
	}
	line, err := r.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read voice choice: %w", err)
	}
	preset, err := soul.LookupVoicePreset(line)
	return preset.ID, err
}

// fillFromEnv populates answers from LOBSLAW_INIT_* env vars for
// container-driven onboarding. Required values missing → error.
func fillFromEnv(ans *initAnswers) error {
	ans.ProviderLabel = envOr("LOBSLAW_INIT_PROVIDER_LABEL", "fast")
	ans.ProviderEndpoint = os.Getenv("LOBSLAW_INIT_PROVIDER_ENDPOINT")
	ans.ProviderModel = os.Getenv("LOBSLAW_INIT_PROVIDER_MODEL")
	ans.ProviderAPIKey = os.Getenv("LOBSLAW_INIT_PROVIDER_API_KEY")
	ans.SoulName = envOr("LOBSLAW_INIT_SOUL_NAME", soul.DefaultName)
	ans.SoulPreset = os.Getenv("LOBSLAW_INIT_SOUL_PRESET")
	ans.Auth.Issuer = os.Getenv("LOBSLAW_INIT_AUTH_ISSUER")
	ans.Auth.JWKSURL = os.Getenv("LOBSLAW_INIT_AUTH_JWKS_URL")

	missing := []string{}
	if ans.ProviderEndpoint == "" {
		missing = append(missing, "LOBSLAW_INIT_PROVIDER_ENDPOINT")
	}
	if ans.ProviderModel == "" {
		missing = append(missing, "LOBSLAW_INIT_PROVIDER_MODEL")
	}
	if ans.ProviderAPIKey == "" {
		missing = append(missing, "LOBSLAW_INIT_PROVIDER_API_KEY")
	}
	if len(missing) > 0 {
		return fmt.Errorf("required env vars missing: %s", strings.Join(missing, ", "))
	}
	return nil
}

// prompt asks question with default; empty reply → default.
func prompt(r *bufio.Reader, question, def string) string {
	if def != "" {
		fmt.Printf("%s [%s]: ", question, def)
	} else {
		fmt.Printf("%s: ", question)
	}
	line, err := r.ReadString('\n')
	if err != nil && err != io.EOF {
		exitWith(fmt.Sprintf("read stdin: %v", err))
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return def
	}
	return line
}

// promptSecret asks for a value with no default; empty reply rejected.
// Not hidden from the terminal — terminal hiding requires x/term and
// portability is poor across docker exec, kubectl exec, etc. The
// value only lives in the generated .env (chmod 0600).
func promptSecret(r *bufio.Reader, question string) string {
	for {
		v := prompt(r, question, "")
		if v != "" {
			return v
		}
		fmt.Fprintln(os.Stderr, "(required; please enter a value)")
	}
}

// runInit does the actual file writes + cert generation after
// answers are collected.
func runInit(ans initAnswers) error {
	ans.Auth.Issuer = strings.TrimSpace(ans.Auth.Issuer)
	ans.Auth.JWKSURL = strings.TrimSpace(ans.Auth.JWKSURL)
	if (ans.Auth.Issuer == "") != (ans.Auth.JWKSURL == "") {
		return errors.New("init REST authentication needs both auth.issuer and auth.jwks_url")
	}
	if ans.AnonymousREST && (ans.Auth.RequireAuth || ans.Auth.Issuer != "" || ans.Auth.AllowHS256 || ans.Auth.JWTSecretRef != "") {
		return errors.New("anonymous REST conflicts with authentication inputs")
	}
	preset, err := soul.LookupVoicePreset(ans.SoulPreset)
	if err != nil {
		return err
	}
	soulContent, err := preset.SoulFile(ans.SoulName)
	if err != nil {
		return err
	}

	certsDir := filepath.Join(ans.Dir, "certs")
	dataDir := filepath.Join(ans.Dir, "data")
	auditDir := filepath.Join(ans.Dir, "audit")
	for _, d := range []string{ans.Dir, certsDir, dataDir, auditDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("mkdir %q: %w", d, err)
		}
	}

	if err := os.MkdirAll(filepath.Join(dataDir, "backups"), 0o700); err != nil {
		return fmt.Errorf("mkdir snapshot target: %w", err)
	}

	// 32 random bytes, base64-std. Matches what memory.Key expects
	// from env:LOBSLAW_MEMORY_KEY resolution.
	keyBytes := make([]byte, crypto.KeySize)
	if _, err := rand.Read(keyBytes); err != nil {
		return fmt.Errorf("generate memory key: %w", err)
	}
	memKey := base64.StdEncoding.EncodeToString(keyBytes)

	// CA + node cert. 10-year CA; 1-year node cert, matching
	// `cluster ca-init` defaults.
	caCertPEM, caKeyPEM, err := mtls.GenerateCA(mtls.CAOpts{
		CommonName: "Lobslaw Cluster CA",
		ValidFor:   mtls.DefaultCAValidity,
	})
	if err != nil {
		return fmt.Errorf("generate CA: %w", err)
	}
	caCertPath := filepath.Join(certsDir, "ca.pem")
	caKeyPath := filepath.Join(certsDir, "ca-key.pem")
	if err := mtls.WriteCAFiles(caCertPath, caKeyPath, caCertPEM, caKeyPEM); err != nil {
		return fmt.Errorf("write CA: %w", err)
	}

	caCert, caKey, err := mtls.LoadCA(caCertPath, caKeyPath)
	if err != nil {
		return fmt.Errorf("reload CA: %w", err)
	}
	nodeCertPEM, nodeKeyPEM, err := mtls.SignNodeCert(caCert, caKey, mtls.SignOpts{
		NodeID:   derivedNodeID(),
		DNSNames: mtls.LoopbackDNSNames(),
		IPs:      mtls.LoopbackIPs(),
		ValidFor: mtls.DefaultNodeCertValidity,
	})
	if err != nil {
		return fmt.Errorf("sign node cert: %w", err)
	}
	nodeCertPath := filepath.Join(certsDir, "node-cert.pem")
	nodeKeyPath := filepath.Join(certsDir, "node-key.pem")
	if err := mtls.WriteNodeFiles(nodeCertPath, nodeKeyPath, nodeCertPEM, nodeKeyPEM); err != nil {
		return fmt.Errorf("write node cert: %w", err)
	}

	// .env — memory key + provider API key. chmod 0600 is required
	// because the provider key is a bearer credential.
	envPath := filepath.Join(ans.Dir, ".env")
	// The provider API key env var name deliberately does NOT match
	// the LOBSLAW_PROVIDER_<LABEL>_<FIELD> pattern — that pattern is
	// the provider-env-override system (pkg/config/env_providers),
	// which treats its values as ref strings (env:VAR) and would
	// try to re-resolve a raw key as a ref, failing with "unknown
	// secret-ref scheme". Using LOBSLAW_<LABEL>_API_KEY keeps the
	// two mechanisms cleanly separated.
	keyVar := fmt.Sprintf("LOBSLAW_%s_API_KEY", strings.ToUpper(ans.ProviderLabel))
	envContent := fmt.Sprintf(
		"# Generated by `lobslaw init` at %s\n"+
			"# DO NOT commit this file — it contains secrets.\n"+
			"LOBSLAW_MEMORY_KEY=%s\n"+
			"%s=%s\n",
		time.Now().UTC().Format(time.RFC3339),
		memKey,
		keyVar, ans.ProviderAPIKey,
	)
	if err := os.WriteFile(envPath, []byte(envContent), 0o600); err != nil {
		return fmt.Errorf("write .env: %w", err)
	}

	// config.toml — rendered from a single-node template.
	cfgPath := filepath.Join(ans.Dir, "config.toml")
	if err := writeConfigTOML(cfgPath, ans, dataDir, auditDir, caCertPath, nodeCertPath, nodeKeyPath, keyVar); err != nil {
		return err
	}

	soulPath := filepath.Join(ans.Dir, "SOUL.md")
	if err := os.WriteFile(soulPath, soulContent, 0o644); err != nil {
		return fmt.Errorf("write SOUL.md: %w", err)
	}

	if ans.Auth.JWKSURL == "" && !ans.AnonymousREST {
		fmt.Println("REST is disabled. Set [auth] issuer and jwks_url for your existing JWT issuer, require_auth = true, then add [[gateway.channels]] type = \"rest\".")
		fmt.Println("Set [gateway] enabled = true and use a valid JWT from that issuer; see docs/user/CHANNELS.md. For loopback-only development, rerun init with --anonymous-rest.")
	}
	return nil
}

// configTemplate is the minimal single-node dev config. Memory is
// enabled with a local-filesystem snapshot target so startup doesn't
// trip the "memory without snapshot target" guard in validateConfig.
// Policy + scheduler + audit + gateway are all on; operators trim
// anything they don't want after review.
// The gateway stays off until asymmetric auth or explicit anonymous development is supplied.
//
// Where a default is a SECURITY posture rather than a convenience, the
// template writes it out explicitly with the alternatives beside it —
// compute.disabled_tools is the current case. An operator who never
// sees a setting never revisits it, and "off unless you ask" is only
// meaningful if asking is discoverable.
const configTemplate = `# Generated by lobslaw init.
# Env-var overrides: LOBSLAW__SECTION__KEY=value
# Secret refs: env:NAME (read from .env or process env)
#
# Node identity is derived at boot from $LOBSLAW_NODE_ID or the
# short hostname; the cert signed below is bound to that same value.

[cluster]
listen_addr = "0.0.0.0:{{.ClusterPort}}"
data_dir    = "{{.DataDir}}"
# bootstrap = true (default): if no peer is reachable via seed_nodes
# within bootstrap_timeout, form a fresh single-voter cluster.
# Set to false on production joiners that must never split-brain.
# bootstrap = true
# bootstrap_timeout = "30s"

[cluster.mtls]
ca_cert   = "{{.CACert}}"
node_cert = "{{.NodeCert}}"
node_key  = "{{.NodeKey}}"

[memory]
enabled = true

[memory.encryption]
key_ref = "env:LOBSLAW_MEMORY_KEY"

[memory.snapshot]
target    = "storage:local-snapshots"
# Add an age public key (age1...) to enable hourly encrypted exports to the target.
# recipients = ["age1..."]
# interval   = "1h"
# keep_last  = 24

[[storage.mounts]]
label = "local-snapshots"
type  = "local"
path  = "{{.DataDir}}/backups"

[policy]
enabled = true

[storage]
enabled = true

[compute]
enabled = true
# default_chain is omitted — no [[compute.chains]] are defined here
# so the resolver falls through to first-provider selection. Add
# chains + set default_chain if you want multi-provider routing.

# What runs WITHOUT being asked about, as a set of labels. Approval is
# a subset check: every label a command carries must be in this set.
#
#   "strict"                        approves nothing
#   "standard"                      approves reads (the default)
#   "trusted"                       approves reads and writes
#   ["reads", "writes", "deletes"]  or say exactly what you mean
#
# Labels are reads, writes, deletes, disrupts, network and privilege.
# "unreadable" cannot be approved, and no mode reaches the hardline
# floor. Run
#     lobslaw policy classify '<command>'
# to see how any command is read, and what each preset does with it.
approval_mode = "standard"

# Tools matching these globs are never registered, so the agent does
# not see them and cannot call them. This is the compiled-in default,
# written out rather than left implicit: a default nobody can read is
# a default nobody revisits.
#
# THIS LIST REPLACES THE DEFAULT — it is not added to it. There is no
# allowlist and no "also disable" syntax: whatever is written here is
# the whole denylist. That is what makes the next line work.
#
# You ENABLE a family by REMOVING it from the list:
#
#   ["remote_*", "debug_*"]   the default, as written below
#   ["remote_*"]              debug_* ON — the 11 operator introspection
#                             tools (debug_soul, debug_policy, ...)
#   ["debug_*"]               remote_* ON — see [[remote]] below, which
#                             also has to name a host before the tools
#                             have anywhere to go
#   []                        nothing disabled, including both families
#
# and you disable something EXTRA by restating the defaults alongside
# it, because they are not inherited:
#
#   ["remote_*", "debug_*", "shell_command"]   the defaults, plus no
#                                              local shell
#
# Deleting the line is NOT the same as setting it to []. An absent key
# means "I have not decided", and takes the default; an empty list
# means "I have decided: all of them".
disabled_tools = {{.DisabledTools}}

[[compute.providers]]
label       = "{{.ProviderLabel}}"
endpoint    = "{{.ProviderEndpoint}}"
model       = "{{.ProviderModel}}"
api_key_ref = "env:{{.ProviderKeyVar}}"
trust_tier  = "public"
capabilities = ["function-calling"]

[compute.limits]
max_tool_calls_per_turn = {{.MaxToolCallsPerTurn}}

[gateway]
enabled              = {{.RESTEnabled}}
http_port            = {{.GatewayHTTPPort}}
confirmation_timeout = "{{.ConfirmationTimeout}}"
{{if .AnonymousREST}}anonymous_rest_scope = "public"
allow_remote_anonymous = false
{{end}}

{{if .RESTEnabled}}
[[gateway.channels]]
type = "rest"
{{end}}

{{if .AuthEnabled}}
[auth]
issuer = {{.AuthIssuer}}
jwks_url = {{.AuthJWKSURL}}
require_auth = true
allow_hs256 = false
{{end}}

[soul]
path = "{{.SoulPath}}"

[audit.local]
enabled     = true
path        = "{{.AuditDir}}/audit.jsonl"
max_size_mb = {{.AuditMaxSizeMB}}
max_files   = {{.AuditMaxFiles}}

[audit.raft]
enabled = true

[discovery]
broadcast = false
`

// portOf extracts the port from a host:port default, so the template
// can pair the compiled-in port with a bind address of its own
// choosing. Panics on a malformed constant: that is a build-time typo
// in this package, not a runtime condition an operator can cause.
func portOf(addr string) string {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		panic("config default is not host:port: " + addr)
	}
	return port
}

// tomlStringList renders a []string as a TOML array literal, so a
// compiled-in default can be written into the generated config as the
// operator would have typed it.
func tomlStringList(items []string) string {
	quoted := make([]string, 0, len(items))
	for _, s := range items {
		quoted = append(quoted, strconv.Quote(s))
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func writeConfigTOML(path string, ans initAnswers, dataDir, auditDir, caCert, nodeCert, nodeKey, providerKeyVar string) error {
	tmpl, err := template.New("config").Parse(configTemplate)
	if err != nil {
		return fmt.Errorf("parse template: %w", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("create %q: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	if err := tmpl.Execute(f, map[string]any{
		"RESTEnabled":      ans.AnonymousREST || ans.Auth.JWKSURL != "",
		"AnonymousREST":    ans.AnonymousREST,
		"AuthEnabled":      ans.Auth.JWKSURL != "",
		"AuthIssuer":       strconv.Quote(ans.Auth.Issuer),
		"AuthJWKSURL":      strconv.Quote(ans.Auth.JWKSURL),
		"DataDir":          dataDir,
		"AuditDir":         auditDir,
		"CACert":           caCert,
		"NodeCert":         nodeCert,
		"NodeKey":          nodeKey,
		"ProviderLabel":    ans.ProviderLabel,
		"ProviderEndpoint": ans.ProviderEndpoint,
		"ProviderModel":    ans.ProviderModel,
		"ProviderKeyVar":   providerKeyVar,
		"SoulPath":         filepath.Join(ans.Dir, "SOUL.md"),
		// Rendered from the compiled-in default rather than typed
		// into the template. The template used to carry its own copy,
		// and when debug_* was added to the default the copy was not
		// updated — so `lobslaw init` would have written a config that
		// silently switched the family back on. A value the code
		// already owns has no business being restated in a string
		// literal three hundred lines away from it.
		"DisabledTools": tomlStringList(tools.DefaultDisabledTools),
		// Ports come from the constants for the same reason. The
		// template writes 0.0.0.0 rather than the compiled-in bind
		// address on purpose — a generated dev config wants every
		// interface — but the PORT is the default, and a second copy of
		// it is a node that starts, looks healthy, and is unreachable.
		"ClusterPort":         portOf(config.DefaultClusterListenAddr),
		"GatewayHTTPPort":     strconv.Itoa(config.DefaultGatewayHTTPPort),
		"MaxToolCallsPerTurn": strconv.Itoa(compute.DefaultMaxToolCallsPerTurn),
		"ConfirmationTimeout": gateway.DefaultPromptTTL.String(),
		"AuditMaxSizeMB":      strconv.Itoa(audit.DefaultMaxSizeMB),
		"AuditMaxFiles":       strconv.Itoa(audit.DefaultMaxFiles),
	}); err != nil {
		return fmt.Errorf("write %q: %w", path, err)
	}
	// Close explicitly: this is a write handle, so the closing flush
	// can fail after Execute has already returned success. Reporting
	// nil there would tell the operator `lobslaw init` wrote a config
	// that is actually truncated. The deferred Close stays as the
	// error-path safety net and no-ops on the second call.
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %q: %w", path, err)
	}
	return nil
}
