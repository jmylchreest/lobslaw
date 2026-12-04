package main

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"time"

	"golang.org/x/term"

	"github.com/jmylchreest/lobslaw/internal/audit"
	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	"github.com/jmylchreest/lobslaw/pkg/mtls"
	"github.com/jmylchreest/lobslaw/pkg/types"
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
	Dir       string
	Providers []config.ProviderConfig
	Secrets   []config.SecretProviderConfig
	LegacyKey string
	SoulName  string
	Hob       *initHob
}

func lobslawInit(args []string) {
	fs := newFlagSet("init", flag.ExitOnError)
	dir := fs.String("dir", defaultInitDir(), "where to write config.toml, .env, SOUL.md, certs/")
	nonInteractive := fs.Bool("non-interactive", envOr("LOBSLAW_NONINTERACTIVE", "") != "", "skip prompts; read values from LOBSLAW_INIT_* env vars")
	force := fs.Bool("force", false, "replace setup files only if the node has never stored data")
	_ = fs.Parse(args)

	absDir, err := filepath.Abs(*dir)
	if err != nil {
		exitWith(fmt.Sprintf("init: resolve output directory: %v", err))
	}
	ans := initAnswers{Dir: absDir}
	if err := checkInitTarget(ans.Dir, *force); err != nil {
		exitWith(fmt.Sprintf("init: %v", err))
	}

	if *nonInteractive {
		if err := fillFromEnv(&ans); err != nil {
			exitWith(fmt.Sprintf("init --non-interactive: %v", err))
		}
	} else {
		if err := fillFromStdin(&ans); err != nil {
			exitWith(fmt.Sprintf("init: %v", err))
		}
	}

	if err := runInit(ans, *force); err != nil {
		exitWith(fmt.Sprintf("init: %v", err))
	}

	fmt.Printf("lobslaw configured in %s\n", ans.Dir)
	fmt.Printf("next steps:\n")
	cfgPath := filepath.Join(ans.Dir, "config.toml")
	envPath := filepath.Join(ans.Dir, ".env")
	fmt.Printf("  1. Verify setup: lobslaw doctor --config %s --env %s\n", shellQuote(cfgPath), shellQuote(envPath))
	fmt.Printf("  2. Start Lobslaw: lobslaw run --config %s --env %s\n", shellQuote(cfgPath), shellQuote(envPath))
	if ans.Hob != nil {
		fmt.Printf("  3. With your enrolled JWT in LOBSLAW_LOGIN_TOKEN, run: lobslaw login --config %s\n", shellQuote(cfgPath))
		fmt.Printf("     Open http://localhost:%d, sign in, and choose Add agent to browse starter hobs.\n", config.DefaultGatewayHTTPPort)
	}
}

func shellQuote(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }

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
	for _, name := range []string{"config.toml", ".env", "SOUL.md", "certs/ca.pem", "certs/ca-key.pem", "certs/node-cert.pem", "certs/node-key.pem"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil || !os.IsNotExist(err) {
			out = append(out, name)
		}
	}
	return out
}

func checkInitTarget(dir string, force bool) error {
	dataPath := filepath.Join(dir, "data")
	data, err := os.Open(dataPath)
	switch {
	case err == nil:
		defer func() { _ = data.Close() }()
		if _, err := data.Readdirnames(1); err == nil {
			return fmt.Errorf("%s already contains node data; use a new setup directory", dataPath)
		} else if !errors.Is(err, io.EOF) {
			return fmt.Errorf("read node data directory: %w", err)
		}
	case !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("check node data directory: %w", err)
	}
	if !force {
		if existing := existingInitFiles(dir); len(existing) > 0 {
			return fmt.Errorf("setup files %s already exist; choose a new directory or pass --force for an unused setup", strings.Join(existing, ", "))
		}
	}
	return nil
}

// fillFromStdin runs the interactive prompt flow. Readline-style:
// one question per line, ENTER accepts default. Detects non-TTY
// stdin and errors with an actionable message so container users
// know to pass --non-interactive or set LOBSLAW_NONINTERACTIVE=1.
func fillFromStdin(ans *initAnswers) error {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return fmt.Errorf("stdin is not a TTY; pass --non-interactive + LOBSLAW_INIT_* env vars, or run with `docker exec -it` / `kubectl exec -it`")
	}

	wizard := initWizard{in: bufio.NewScanner(os.Stdin), out: os.Stdout}
	return wizard.collect(ans)
}

// fillFromEnv populates answers from LOBSLAW_INIT_* env vars for
// container-driven onboarding. Required values missing → error.
func fillFromEnv(ans *initAnswers) error {
	p := config.ProviderConfig{
		Label: envOr("LOBSLAW_INIT_PROVIDER_LABEL", "fast"), Endpoint: os.Getenv("LOBSLAW_INIT_PROVIDER_ENDPOINT"),
		Model: os.Getenv("LOBSLAW_INIT_PROVIDER_MODEL"), APIKeyRef: os.Getenv("LOBSLAW_INIT_PROVIDER_API_KEY_REF"),
		TrustTier: types.TrustPublic,
	}
	ans.LegacyKey = os.Getenv("LOBSLAW_INIT_PROVIDER_API_KEY")
	ans.SoulName = envOr("LOBSLAW_INIT_SOUL_NAME", "assistant")

	missing := []string{}
	if p.Endpoint == "" {
		missing = append(missing, "LOBSLAW_INIT_PROVIDER_ENDPOINT")
	}
	if p.Model == "" {
		missing = append(missing, "LOBSLAW_INIT_PROVIDER_MODEL")
	}
	if p.APIKeyRef == "" && ans.LegacyKey == "" {
		missing = append(missing, "LOBSLAW_INIT_PROVIDER_API_KEY_REF or LOBSLAW_INIT_PROVIDER_API_KEY")
	}
	if len(missing) > 0 {
		return fmt.Errorf("required env vars missing: %s", strings.Join(missing, ", "))
	}
	if p.APIKeyRef != "" && ans.LegacyKey != "" {
		return fmt.Errorf("set either LOBSLAW_INIT_PROVIDER_API_KEY_REF or LOBSLAW_INIT_PROVIDER_API_KEY")
	}
	if p.APIKeyRef != "" && !validInitSecretRef(p.APIKeyRef) {
		return fmt.Errorf("LOBSLAW_INIT_PROVIDER_API_KEY_REF must be env:VARIABLE or file:/absolute/path")
	}
	if ans.LegacyKey != "" {
		if !initEnvName.MatchString(initProviderKeyVar(p.Label)) {
			return fmt.Errorf("LOBSLAW_INIT_PROVIDER_LABEL must use letters, digits, hyphens or underscores with a locally stored API key")
		}
		p.APIKeyRef = "env:" + initProviderKeyVar(p.Label)
	}
	ans.Providers = []config.ProviderConfig{p}
	return nil
}

// runInit does the actual file writes + cert generation after
// answers are collected.
func runInit(ans initAnswers, force bool) error {
	if err := os.MkdirAll(ans.Dir, 0o700); err != nil {
		return fmt.Errorf("create setup directory: %w", err)
	}
	lockPath := filepath.Join(ans.Dir, ".lobslaw-init.lock")
	lock, err := os.OpenFile(lockPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("reserve setup directory: %w", err)
	}
	defer func() { _ = os.Remove(lockPath) }()
	if err := lock.Close(); err != nil {
		return fmt.Errorf("close setup lock: %w", err)
	}
	// Check again after acquiring the lock: the interactive prompts
	// could have been open while another setup finished.
	if err := checkInitTarget(ans.Dir, force); err != nil {
		return err
	}
	certsDir := filepath.Join(ans.Dir, "certs")
	dataDir := filepath.Join(ans.Dir, "data")
	auditDir := filepath.Join(ans.Dir, "audit")
	for _, d := range []string{certsDir, dataDir, auditDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("mkdir %q: %w", d, err)
		}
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

	envPath := filepath.Join(ans.Dir, ".env")
	if err := writeInitEnv(envPath, memKey, ans); err != nil {
		return fmt.Errorf("write .env: %w", err)
	}

	// config.toml — rendered from a single-node template.
	cfgPath := filepath.Join(ans.Dir, "config.toml")
	if err := writeConfigTOML(cfgPath, ans, dataDir, auditDir, caCertPath, nodeCertPath, nodeKeyPath); err != nil {
		return err
	}

	// SOUL.md — minimal sensible default.
	soulPath := filepath.Join(ans.Dir, "SOUL.md")
	soulContent := fmt.Sprintf(`---
name: %s
scope: default
emotive_style:
  emoji_usage: minimal
  excitement: 5
  formality: 5
  directness: 6
  sarcasm: 2
  humor: 3
---

You are %s. Answer clearly and truthfully. Refuse destructive
actions that aren't explicitly authorized. Prefer short, direct
replies over preamble.
`, tomlString(ans.SoulName), ans.SoulName)
	if err := os.WriteFile(soulPath, []byte(soulContent), 0o644); err != nil {
		return fmt.Errorf("write SOUL.md: %w", err)
	}

	return nil
}

// configTemplate is the minimal single-node dev config. Memory is
// enabled with a local-filesystem snapshot target so startup doesn't
// trip the "memory without snapshot target" guard in validateConfig.
// Policy + scheduler + audit + gateway are all on; operators trim
// anything they don't want after review.
//
// Where a default is a SECURITY posture rather than a convenience, the
// template writes it out explicitly with the alternatives beside it —
// compute.disabled_tools is the current case. An operator who never
// sees a setting never revisits it, and "off unless you ask" is only
// meaningful if asking is discoverable.
const configTemplate = `# Generated by lobslaw init.
# Env-var overrides: LOBSLAW__SECTION__KEY=value
# Credentials use secret references. See configuration/secrets in the docs.
#
# Node identity is derived at boot from $LOBSLAW_NODE_ID or the
# short hostname; the cert signed below is bound to that same value.

[cluster]
listen_addr = "0.0.0.0:{{.ClusterPort}}"
data_dir    = {{.DataDir}}
# bootstrap = true (default): if no peer is reachable via seed_nodes
# within bootstrap_timeout, form a fresh single-voter cluster.
# Set to false on production joiners that must never split-brain.
# bootstrap = true
# bootstrap_timeout = "30s"

[cluster.mtls]
ca_cert   = {{.CACert}}
node_cert = {{.NodeCert}}
node_key  = {{.NodeKey}}

[memory]
enabled = true

[memory.encryption]
key_ref = "env:LOBSLAW_MEMORY_KEY"

[memory.snapshot]
target    = "storage:local-snapshots"

[[storage.mounts]]
label = "local-snapshots"
type  = "local"
path  = {{.SnapshotDir}}

[policy]
enabled = true

[storage]
enabled = true

[compute]
enabled = true
# More providers are available for routing; only an explicit backup
# or chain configuration routes work away from the first provider.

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

{{range .Answers.Providers}}
[[compute.providers]]
label        = {{quote .Label}}
endpoint     = {{quote .Endpoint}}
model        = {{quote .Model}}
{{if .Driver -}}
driver       = {{quote .Driver}}
{{end -}}
{{if .APIKeyRef -}}
api_key_ref  = {{quote .APIKeyRef}}
{{end -}}
trust_tier   = {{quote (tierName .TrustTier)}}
capabilities = ["function-calling"]
{{end}}
{{range .Answers.Secrets}}
[[secrets.providers]]
label  = {{quote .Label}}
driver = {{quote .Driver}}
{{end}}

[compute.limits]
max_tool_calls_per_turn = {{.MaxToolCallsPerTurn}}

[gateway]
enabled              = true
http_port            = {{.GatewayHTTPPort}}
confirmation_timeout = "{{.ConfirmationTimeout}}"

[[gateway.channels]]
type = "rest"
{{with .Answers.Hob}}
[compute-teams]
enabled = true

[ui-web]
enabled = true
hearth  = true

[auth]
require_auth = true
issuer       = {{quote .Issuer}}
jwks_url     = {{quote .JWKSURL}}

[[user]]
id = "owner"

[[user.channels]]
type    = "rest"
address = {{quote .Subject}}
{{end}}
{{if .LocalModel}}
# Ollama listens on loopback. The egress proxy blocks loopback by
# default; this allowlist is node-wide. Enable it only on a node
# where those loopback services may be reached by allowed callers.
# [security]
# egress_allow_ranges = ["127.0.0.1/32"]
{{end}}

[soul]
path  = {{.SoulPath}}
scope = "default"

[audit.local]
enabled     = true
path        = {{.AuditPath}}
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

func tomlString(s string) string {
	encoded, _ := json.Marshal(s)
	return strings.ReplaceAll(string(encoded), "\x7f", `\u007f`)
}

func writeConfigTOML(path string, ans initAnswers, dataDir, auditDir, caCert, nodeCert, nodeKey string) error {
	tmpl, err := template.New("config").Funcs(template.FuncMap{
		"quote":    tomlString,
		"tierName": func(tier types.TrustTier) string { return tier.String() },
	}).Parse(configTemplate)
	if err != nil {
		return fmt.Errorf("parse template: %w", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("create %q: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	if err := tmpl.Execute(f, map[string]any{
		"Answers":     ans,
		"LocalModel":  slices.ContainsFunc(ans.Providers, func(p config.ProviderConfig) bool { return p.TrustTier == types.TrustLocal }),
		"DataDir":     tomlString(dataDir),
		"SnapshotDir": tomlString(filepath.Join(dataDir, "snapshots")),
		"AuditPath":   tomlString(filepath.Join(auditDir, "audit.jsonl")),
		"CACert":      tomlString(caCert),
		"NodeCert":    tomlString(nodeCert),
		"NodeKey":     tomlString(nodeKey),
		"SoulPath":    tomlString(filepath.Join(ans.Dir, "SOUL.md")),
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

// Avoid the LOBSLAW_PROVIDER_* prefix reserved for provider overrides.
func initProviderKeyVar(label string) string {
	name := strings.ReplaceAll(strings.ToUpper(label), "-", "_")
	if strings.HasPrefix(name, "PROVIDER_") {
		name = "MODEL_" + name
	}
	return "LOBSLAW_" + name + "_API_KEY"
}

func writeInitEnv(path, memoryKey string, ans initAnswers) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".lobslaw-env-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "\t", `\t`)
	_, err = fmt.Fprintf(f, "# Generated by lobslaw init at %s. Keep this file private.\nLOBSLAW_MEMORY_KEY=%s\n", time.Now().UTC().Format(time.RFC3339), memoryKey)
	if err == nil && ans.LegacyKey != "" {
		_, err = fmt.Fprintf(f, "%s=\"%s\"\n", initProviderKeyVar(ans.Providers[0].Label), escape.Replace(ans.LegacyKey))
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
