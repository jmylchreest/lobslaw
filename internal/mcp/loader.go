package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/egress"
	"github.com/jmylchreest/lobslaw/internal/sandbox"
	"github.com/jmylchreest/lobslaw/internal/tools"

	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// Loader discovers .mcp.json manifests, spawns each declared
// server, and presents their tools to the agent via a
// compute.SkillDispatcher — MCP tools are dispatched through the
// same path skills are (name-based, JSON params, stdout/stderr
// capture), which keeps the agent's mental model uniform and reuses
// the per-turn budget accounting.
type Loader struct {
	secretResolver SecretResolver
	clientInfo     ClientInfo
	proxyURL       func(role string, isolated bool) string
	operatorPolicy func(server string) *sandbox.Policy
	cacheDir       string
	// userNamespaces says whether to try namespaces before falling back to
	// the host's; tests about the loader stand in for it.
	userNamespaces func() bool
	// apply is sandbox.Apply; tests about the loader stand in for it.
	apply       func(*exec.Cmd, *sandbox.Policy) (*sandbox.Confinement, error)
	egressFor   func(server string) egress.Client
	allowRemote bool
	trustFloor  func() types.TrustTier
	log         *slog.Logger
	warned      sandbox.OnceWarner

	closed  bool
	mu      sync.Mutex
	servers map[string]*managedServer // serverName → running client
	tools   map[string]*managedTool   // toolName → owning server + metadata
	// declared is every operator-provenance entry, started or not; runtime additions may not take these names.
	declared map[string]ServerConfig
	// pins is each server's approved tool definitions by raw name; kept across reconnects.
	pins     map[string]map[string]pin
	starting map[string]context.CancelFunc
}

// LoaderConfig wires the loader's dependencies. ClientInfo defaults
// to "lobslaw"/"dev" when empty; SecretResolver is required when
// any discovered manifest uses secret_env.
type LoaderConfig struct {
	SecretResolver SecretResolver
	ClientInfo     ClientInfo
	Logger         *slog.Logger

	// ProxyURL returns the HTTPS_PROXY URL for a given role
	// ("mcp/<server-name>"); isolated asks for the egress socket form a
	// server in its own network namespace can reach. Wired to the
	// egress provider in production. Nil → no proxy injected
	// (subprocess egresses directly; only safe when smokescreen
	// isn't running, e.g. tests).
	ProxyURL func(role string, isolated bool) string

	// OperatorPolicy returns a server's policy.d/mcp/<name>.toml, or
	// nil. Read at every spawn, so an edit applies from the next start.
	OperatorPolicy func(server string) *sandbox.Policy

	// CacheDir is the absolute root under which each launcher server
	// gets a private directory for its package caches and tools. Empty
	// means no node data_dir: a launcher server then fails to start
	// rather than share a cache.
	CacheDir string

	// Egress supplies remote servers' clients under role mcp/<name>. Nil is the active provider.
	Egress egress.Provider

	// AllowRemote is [mcp] allow_remote, applied to every source of servers.
	AllowRemote bool

	// TrustFloor reads the soul's min_trust_tier per call. Nil is no floor.
	TrustFloor func() types.TrustTier
}

// NewLoader constructs an empty loader. No servers are spawned
// until Start is called.
func NewLoader(cfg LoaderConfig) *Loader {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	egressFor := egress.ForMCP
	if cfg.Egress != nil {
		egressFor = func(server string) egress.Client { return cfg.Egress.For(egress.MCPRole(server)) }
	}
	trustFloor := cfg.TrustFloor
	if trustFloor == nil {
		trustFloor = func() types.TrustTier { return compute.TrustUnsetFloor }
	}
	return &Loader{
		secretResolver: cfg.SecretResolver,
		clientInfo:     cfg.ClientInfo,
		proxyURL:       cfg.ProxyURL,
		operatorPolicy: cfg.OperatorPolicy,
		cacheDir:       cfg.CacheDir,
		userNamespaces: userNamespacesUsable,
		apply:          sandbox.Apply,
		egressFor:      egressFor,
		allowRemote:    cfg.AllowRemote,
		trustFloor:     trustFloor,
		log:            logger,
		servers:        make(map[string]*managedServer),
		tools:          make(map[string]*managedTool),
		declared:       make(map[string]ServerConfig),
		pins:           make(map[string]map[string]pin),
		starting:       make(map[string]context.CancelFunc),
	}
}

// proxyEnv returns the proxy environment for the given server-role,
// or nil when no proxyURL function is wired.
func (l *Loader) proxyEnv(role string, isolated bool) []string {
	if l.proxyURL == nil {
		return nil
	}
	return egress.SubprocessProxyEnv(l.proxyURL(role, isolated))
}

// managedServer is one live MCP server the loader is responsible
// for. Keeps the client handle + resolved config so Close can
// Wait() the subprocess cleanly.
type managedServer struct {
	name    string
	command string
	args    []string
	client  *Client
	// cfg is what the server was started from, kept so a lost
	// session can be rebuilt without the operator's config being
	// re-read — and without the credential being anywhere new.
	cfg ServerConfig

	// lastErr and lastCallAt are what health is derived from. Set on
	// every invoke, so "healthy" means the last call worked rather
	// than the constant true it used to be.
	lastErr    string
	lastCallAt time.Time

	// confinement is what the sandbox applied at spawn; nil for a remote server.
	confinement *sandbox.EnforcementReport

	// withheld is each listed tool awaiting re-approval, by raw name.
	withheld map[string]withheldTool
}

// managedTool is one tool sourced from an MCP server. We keep both
// the server pointer (for CallTool dispatch) and the advertised
// schema (for future ToolDef generation when we wire the compute
// Registry-side integration). rawName is the tool's name as the
// upstream MCP server knows it; the Loader's tools map is keyed
// (and the Tool.Name field exposed to lobslaw) by the namespaced
// form "<server>.<rawName>" to prevent collisions across servers
// that happen to define identically-named tools.
type managedTool struct {
	tool    Tool
	rawName string
	server  *managedServer
	// digest is the pin admitted for the definition, the same identity pinning compares.
	digest string
}

// Start launches every discovered-and-enabled server, initializes
// each, and catalogues its tools. Errors from one server are
// logged + isolate that server — other servers still come up so
// a misconfigured plugin doesn't take down the whole MCP layer.
func (l *Loader) Start(ctx context.Context, discovered []DiscoveredManifest) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	for _, d := range discovered {
		for name, cfg := range d.Manifest.MCPServers {
			l.declare(name, cfg)
		}
	}
	for _, d := range discovered {
		for name, cfg := range d.Manifest.MCPServers {
			if cfg.Disabled {
				l.log.Info("mcp: skipping disabled server", "name", name, "plugin", d.PluginDir)
				continue
			}
			if _, exists := l.servers[name]; exists || l.starting[name] != nil {
				l.log.Warn("mcp: duplicate server name — keeping first",
					"name", name, "plugin", d.PluginDir)
				continue
			}
			if err := l.loadServerLocked(ctx, name, cfg); err != nil {
				l.log.Warn("mcp: server failed to start",
					"name", name, "plugin", d.PluginDir, "err", err)
			}
		}
	}
	return nil
}

// StartDirect launches MCP servers supplied directly from the
// top-level [[mcp.servers]] TOML block (no plugin manifest needed).
// Operators configure external integrations (Gmail, Slack, GitHub)
// without wrapping them in a plugin. Failures per server are
// isolated and logged.
func (l *Loader) StartDirect(ctx context.Context, servers map[string]ServerConfig) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	for name, cfg := range servers {
		l.declare(name, cfg)
	}
	for name, cfg := range servers {
		if cfg.Disabled {
			l.log.Info("mcp: skipping disabled server", "name", name, "source", "config")
			continue
		}
		if _, exists := l.servers[name]; exists || l.starting[name] != nil {
			l.log.Warn("mcp: duplicate server name — keeping first", "name", name, "source", "config")
			continue
		}
		if err := l.loadServerLocked(ctx, name, cfg); err != nil {
			l.log.Warn("mcp: server failed to start", "name", name, "source", "config", "err", err)
		}
	}
	return nil
}

// transportFor opens the wire to one server, and for a subprocess
// returns what the sandbox applied to it.
//
// Two shapes, one difference that matters: a subprocess is handed
// HTTPS_PROXY and may ignore it unless it runs in its own network
// namespace, while a remote server is reached through the egress
// client itself, so the role's ACL is enforced rather than suggested.
// Both carry role "mcp/<name>" either way, so the ACL is written once
// and reads the same for both.
func (l *Loader) transportFor(ctx context.Context, name string, cfg ServerConfig, env []string) (Transport, *sandbox.EnforcementReport, error) {
	if cfg.Remote() {
		target, err := config.ParseMCPRemoteURL(cfg.URL)
		if err != nil {
			return nil, nil, err
		}
		header, err := cfg.ResolvedHeaders(l.secretResolver)
		if err != nil {
			return nil, nil, err
		}
		t, err := NewSSETransport(ctx, SSEConfig{
			Client: l.egressFor(name).HTTPClient(),
			URL:    target.String(),
			Header: header,
		})
		return t, nil, err
	}

	if strings.TrimSpace(cfg.Command) == "" {
		return nil, nil, errors.New("needs either a command (stdio) or a url (remote)")
	}
	return l.spawnStdio(ctx, name, cfg, env)
}

// loadServerLocked starts a server newly taken from config or a runtime addition.
// reconnect calls startServerLocked directly, so the unpinned WARN is logged once per load.
func (l *Loader) loadServerLocked(ctx context.Context, name string, cfg ServerConfig) error {
	if spec, unpinned := cfg.unpinnedPackage(); unpinned {
		l.log.Warn("mcp: server launches a package with no exact version, so each start may run a newer release",
			"name", name, "spec", spec)
	}
	return l.startServerLocked(ctx, name, cfg)
}

// startServerLocked spawns one server. Separated so tests can
// substitute a fake transport by calling the inner method with a
// pre-wired client. Caller must hold l.mu.
func (l *Loader) startServerLocked(ctx context.Context, name string, cfg ServerConfig) error {
	if l.closed {
		return errors.New("mcp: loader is closed")
	}
	// Before the secret resolver and before install: a malformed
	// server should be reported as malformed, not as whichever
	// side-effect it reached first.
	if err := cfg.Validate(l.allowRemote); err != nil {
		return fmt.Errorf("mcp: server %q: %w", name, err)
	}
	if cfg.networkACL() == networkACLAdvisory {
		l.warned.Warn(l.log, "advisory\x00"+name,
			"mcp: networks is advisory for this stdio server; without network_isolation it can connect to any host directly",
			"server", name, "networks", cfg.Networks)
	}

	if l.starting[name] != nil {
		return fmt.Errorf("mcp: server %q is already starting", name)
	}
	startCtx, cancel := context.WithCancel(ctx)
	l.starting[name] = cancel
	// Reserve the name so a slow handshake releases the catalogue without racing another start.
	l.mu.Unlock()
	client, tools, confinement, err := l.connectServer(startCtx, name, cfg)
	l.mu.Lock()
	delete(l.starting, name)
	if err == nil {
		err = startCtx.Err()
	}
	cancel()
	if err != nil {
		if client != nil {
			_ = client.Close()
		}
		return err
	}

	srv := &managedServer{
		name:        name,
		command:     cfg.Command,
		args:        cfg.Args,
		client:      client,
		cfg:         cfg,
		confinement: confinement,
	}
	l.servers[name] = srv
	pins, first := l.toolPinsLocked(name)
	for _, t := range tools {
		raw := t.Name
		qualified := name + "." + raw
		if _, collision := l.tools[qualified]; collision {
			l.log.Warn("mcp: qualified-name collision — keeping first",
				"tool", qualified, "server", name)
			continue
		}
		approved, ok := l.admitLocked(srv, pins, first, t)
		if !ok {
			continue
		}
		t, ok := l.vetTool(name, cfg, t)
		if !ok {
			continue
		}
		// Tool exposed to the compute layer carries the namespaced
		// name so the LLM sees e.g. "gmail.search" instead of just
		// "search" (which would collide across servers).
		t.Name = qualified
		l.tools[qualified] = &managedTool{tool: t, rawName: raw, server: srv, digest: approved.digest}
		pins[raw] = approved
	}
	for _, raw := range unofferedTools(cfg.ReadOnlyTools, tools) {
		l.log.Warn("mcp: read_only_tools names a tool the server does not offer", "server", name, "tool", raw)
	}
	// A tool_risk key the server never lists is a typo, so it gets the same warning.
	for _, raw := range unofferedTools(slices.Sorted(maps.Keys(cfg.ToolRisk)), tools) {
		l.log.Warn("mcp: tool_risk names a tool the server does not offer", "server", name, "tool", raw)
	}
	l.log.Info("mcp: server ready",
		"name", name, "server_name", client.ServerInfo().Name,
		"tools", len(tools))
	return nil
}

// unofferedTools checks the server's own list, so a tool awaiting pin approval still counts as offered.
func unofferedTools(names []string, offered []Tool) []string {
	var missing []string
	for _, n := range names {
		if !slices.ContainsFunc(offered, func(t Tool) bool { return t.Name == n }) {
			missing = append(missing, n)
		}
	}
	return missing
}

func (l *Loader) connectServer(ctx context.Context, name string, cfg ServerConfig) (*Client, []Tool, *sandbox.EnforcementReport, error) {
	env, err := cfg.ResolvedEnv(l.secretResolver)
	if err != nil {
		return nil, nil, nil, err
	}

	if len(cfg.Install) > 0 {
		if err := l.runInstall(ctx, name, cfg, env); err != nil {
			return nil, nil, nil, err
		}
	}

	ctx, cancel := context.WithTimeout(ctx, serverConnectTimeout)
	defer cancel()

	transport, confinement, err := l.transportFor(ctx, name, cfg, env)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("mcp: server %q: %w", name, err)
	}
	client, err := NewClient(Config{Transport: transport, ClientInfo: l.clientInfo})
	if err != nil {
		_ = transport.Close()
		return nil, nil, nil, fmt.Errorf("mcp: server %q: %w", name, err)
	}
	if _, err := client.Initialize(ctx); err != nil {
		_ = client.Close()
		return nil, nil, nil, fmt.Errorf("mcp: server %q initialize: %w", name, err)
	}
	tools, err := client.ListTools(ctx)
	if err != nil {
		_ = client.Close()
		return nil, nil, nil, fmt.Errorf("mcp: server %q tools/list: %w", name, err)
	}

	return client, tools, confinement, nil
}

// reconnect rebuilds one server's client from the config it was
// started with.
//
// Same path as startup, deliberately: a rebuilt session has to be
// initialised and its tools re-listed, and a second construction path
// would be the one that drifts. The old client is closed first so a
// half-open stream does not outlive the entry that owned it.
func (l *Loader) reconnect(ctx context.Context, name string) error {
	l.mu.Lock()
	srv, ok := l.servers[name]
	if !ok {
		l.mu.Unlock()
		return fmt.Errorf("mcp: server %q is not running", name)
	}
	cfg := srv.cfg
	old := srv.client
	// Tools are re-registered by startServerLocked; dropping them
	// first keeps the collision check from rejecting its own entries.
	// Each tier is recorded before deletion: the rebuild may list different annotations.
	before := make(map[string]types.RiskTier)
	for qualified, mt := range l.tools {
		if mt.server == srv {
			before[qualified] = mt.risk()
			delete(l.tools, qualified)
		}
	}
	delete(l.servers, name)
	err := l.startServerLocked(ctx, name, cfg)
	if err == nil {
		l.logRiskChanges(name, before)
	}
	l.mu.Unlock()

	if old != nil {
		_ = old.Close()
	}
	return err
}

// logRiskChanges warns about tiers the rebuild moved. Caller must hold l.mu.
func (l *Loader) logRiskChanges(server string, before map[string]types.RiskTier) {
	// The rebuild built a new managedServer, so match by name, not pointer.
	matching := make(map[string]*managedTool, len(before))
	for qualified, mt := range l.tools {
		if mt.server.name == server {
			matching[qualified] = mt
		}
	}
	for _, qualified := range slices.Sorted(maps.Keys(matching)) {
		mt := matching[qualified]
		old, known := before[qualified]
		now := mt.risk()
		// A tool new on the server is a change of catalogue, not a moved tier.
		if !known || now == old {
			continue
		}
		if now.Above(old) {
			l.log.Warn("mcp: tool risk raised after reconnect", "server", server, "tool", mt.rawName, "from", old, "to", now)
		} else {
			l.log.Warn("mcp: tool risk lowered after reconnect; check the server's annotations", "server", server, "tool", mt.rawName, "from", old, "to", now)
		}
	}
}

// recordCallOutcome is what health is derived from.
//
// Written after any rebuild and retry, so a session that expired and
// was rebuilt reports the outcome the CALLER saw rather than the
// transient 404 in the middle — which is the honest answer and also
// the one that stops a self-healing server looking broken.
func (l *Loader) recordCallOutcome(server string, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	srv, ok := l.servers[server]
	if !ok {
		return
	}
	srv.lastCallAt = time.Now()
	if err != nil {
		srv.lastErr = err.Error()
		return
	}
	srv.lastErr = ""
}

// toolByName reads one tool under the lock.
func (l *Loader) toolByName(name string) (*managedTool, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	t, ok := l.tools[name]
	return t, ok
}

// runInstall executes the configured install command before the
// server is spawned. Output is captured + logged; install timeout
// is generous (5 min) since first-run package fetches can be slow
// over a cold pip/npm cache. Subsequent boots are fast because
// uv/bun cache hits are no-ops.
func (l *Loader) runInstall(ctx context.Context, name string, cfg ServerConfig, env []string) error {
	install := cfg.Install
	if len(install) == 0 {
		return nil
	}
	installCtx, cancel := context.WithTimeout(ctx, dependencyInstallTimeout)
	defer cancel()

	// DECISION: install runs under the server's own policy and cache, not
	// unsandboxed. The server can write its cache, so anything unconfined
	// that ran from it would hand the server a way out. Registry access is
	// the proxy's, as before: only network isolation is dropped, because
	// the registry is not among the hosts the server itself may reach. A
	// node that requires netns keeps it for install too, rather than
	// refusing the server, so its networks must then name the registry.
	cache, err := l.serverCache(name, cfg.Command, install[0])
	if err != nil {
		return fmt.Errorf("mcp: server %q install: %w", name, err)
	}
	installCfg := cfg
	installCfg.NetworkIsolation = cfg.NetworkIsolation && slices.Contains(sandbox.Required(), sandbox.MechNetNS)
	l.log.Info("mcp: install starting", "server", name, "command", install)
	err = l.inNamespaces(name, installCfg, func(hostNS bool) error {
		cmd := exec.CommandContext(installCtx, install[0], install[1:]...)
		policy, envNames, err := l.serverPolicy(name, installCfg, cache, hostNS, cmd.Path)
		if err != nil {
			return fmt.Errorf("mcp: server %q install policy: %w", name, err)
		}
		cmd.Env = l.serverEnv(name, envNames, env, cache, installCfg.NetworkIsolation)
		conf, err := l.confine(cmd, name, installCfg, policy)
		if err != nil {
			return fmt.Errorf("mcp: server %q install: %w", name, err)
		}
		out, err := cmd.CombinedOutput()
		// On every path: reading it also releases the report pipe.
		rep := conf.Report()
		// Never ran, so its report is empty and would hide the cause.
		if _, exited := errors.AsType[*exec.ExitError](err); err != nil && !exited {
			return fmt.Errorf("mcp: server %q install: %w", name, err)
		}
		if err := rep.Err(); err != nil {
			return fmt.Errorf("mcp: server %q install sandbox: %w", name, err)
		}
		if rep.Error != "" {
			return fmt.Errorf("mcp: server %q install sandbox: %s", name, rep.Error)
		}
		if err != nil {
			return fmt.Errorf("mcp: server %q install %v failed: %w (output: %s)", name, install, err, strings.TrimSpace(string(out)))
		}
		return nil
	})
	if err != nil {
		return err
	}
	l.log.Info("mcp: install complete", "server", name)
	return nil
}

// registerServer is the test-facing hook that lets unit tests
// attach a fake transport-backed client instead of spawning a
// subprocess. Not intended for production callers.
func (l *Loader) registerServer(name string, client *Client, tools []Tool, cfg ServerConfig) {
	l.mu.Lock()
	defer l.mu.Unlock()
	srv := &managedServer{name: name, client: client, cfg: cfg}
	l.servers[name] = srv
	for _, t := range tools {
		digest, _ := toolDigest(t)
		t, ok := l.vetTool(name, cfg, t)
		if !ok {
			continue
		}
		raw := t.Name
		qualified := name + "." + raw
		t.Name = qualified
		l.tools[qualified] = &managedTool{tool: t, rawName: raw, server: srv, digest: digest}
	}
}

// Close tears down every server. Best-effort — individual Close
// errors are logged but don't short-circuit the sweep. Idempotent.
func (l *Loader) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	for _, cancel := range l.starting {
		cancel()
	}
	for name, srv := range l.servers {
		if err := srv.client.Close(); err != nil {
			l.log.Warn("mcp: server close failed", "name", name, "err", err)
		}
	}
	l.servers = make(map[string]*managedServer)
	l.tools = make(map[string]*managedTool)
	return nil
}

// Has satisfies compute.SkillDispatcher. Reports whether name is
// known to any running MCP server's tool catalogue.
func (l *Loader) Has(name string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, ok := l.tools[name]
	return ok
}

// OperatorRead reports whether the operator declared name read-only, and binds the entry it checked.
func (l *Loader) OperatorRead(name string) (any, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	t, ok := l.tools[name]
	if !ok || !t.declaredRead() {
		return nil, false
	}
	return t.binding(), true
}

// RiskTier reports the live tier of name, which a reconnect can raise after startup registration,
// and binds the entry it read so Invoke can refuse a different one.
func (l *Loader) RiskTier(name string) (types.RiskTier, any, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	t, ok := l.tools[name]
	if !ok {
		return "", nil, false
	}
	return t.risk(), t.binding(), true
}

// risk only rises: default, destructiveHint and tool_risk each argue up, never down.
func (t *managedTool) risk() types.RiskTier {
	risk := types.RiskCommunicating
	if a := t.tool.Annotations; a != nil && a.DestructiveHint != nil && *a.DestructiveHint {
		risk = types.RiskIrreversible
	}
	if declared, ok := t.server.cfg.ToolRisk[t.rawName]; ok && declared.Above(risk) {
		risk = declared
	}
	return risk
}

// toolBinding identifies the server, tool, admitted definition and tier a policy decision covered.
// The tier is here because annotations sit outside the digest, so a reconnect can raise it alone.
type toolBinding struct {
	server, url, command, args, rawName, digest string
	risk                                        types.RiskTier
}

func (t *managedTool) binding() toolBinding {
	cfg := t.server.cfg
	return toolBinding{
		server: t.server.name, url: cfg.URL, command: cfg.Command, args: strings.Join(cfg.Args, "\x00"),
		rawName: t.rawName, digest: t.digest, risk: t.risk(),
	}
}

// holds reports whether t is still the declared read that policy bound, or nothing was bound.
func (t *managedTool) holds(bound any) bool {
	return bound == nil || (t.declaredRead() && bound == any(t.binding()))
}

func (t *managedTool) declaredRead() bool {
	return slices.Contains(t.server.cfg.ReadOnlyTools, t.rawName)
}

// Invoke dispatches a tool call to the owning MCP server. Errors
// from the wire (transport, protocol, malformed response) surface
// as Go errors so the agent records them as tool-call errors; a
// tool that logically failed (IsError=true in the MCP response)
// comes back with ExitCode=1 and its content joined into Stderr so
// the LLM sees the failure message.
func (l *Loader) Invoke(ctx context.Context, req compute.SkillInvokeRequest) (*compute.SkillInvokeResult, error) {
	l.mu.Lock()
	t, ok := l.tools[req.Name]
	l.mu.Unlock()
	if !ok {
		return nil, l.missingToolErr(req.Name)
	}
	// A replacement entry, even another declared read, must not receive arguments policy passed for this one.
	// A relist between the policy check and here may have swapped the entry or raised its tier.
	if !t.holds(req.OperatorReadBinding) || (req.CheckedBinding != nil && req.CheckedBinding != any(t.binding())) {
		return nil, fmt.Errorf("mcp: %q changed after it was checked; ask again", req.Name)
	}
	// Checked per call: the soul's floor is tunable at runtime.
	if floor, tier := l.trustFloor(), config.EffectiveMCPTrustTier(t.server.cfg.TrustTier); !compute.MeetsFloor(floor, tier) {
		return nil, fmt.Errorf("mcp: server %q: %w", t.server.name, &compute.ErrBelowTrustFloor{
			Floor: floor, Considered: []compute.TrustCandidate{{Label: t.server.name, Tier: tier}},
		})
	}

	// Diagnostic telemetry. Arg keys only (no values) at INFO so
	// secrets/PII don't leak into logs; full arg payload + duration
	// + result size at DEBUG for deep debugging. Error path always
	// at WARN with the upstream message so operators can tell why a
	// turn went sideways without enabling debug.
	argKeys := make([]string, 0, len(req.Params))
	for k := range req.Params {
		argKeys = append(argKeys, k)
	}
	l.log.Info("mcp: tool call",
		"server", t.server.name,
		"tool", t.rawName,
		"qualified", req.Name,
		"arg_keys", argKeys)
	start := time.Now()

	served := t.server
	res, err := t.server.client.CallTool(ctx, t.rawName, req.Params)
	if err != nil && errors.Is(err, ErrSessionGone) {
		// A remote session is not forever: the server restarts, an
		// idle stream is reaped, a proxy times the connection out.
		// The endpoint and the credential are still good, so the
		// recovery is to build a new session — not to report the
		// integration broken and wait for someone to restart the
		// node, which is what happened before this existed.
		//
		// Once. A server refusing the freshly-built session too is
		// saying something other than "that id is stale", and
		// retrying a second time would turn a bad config into a
		// loop.
		l.log.Info("mcp: session lost; rebuilding",
			"server", t.server.name, "tool", t.rawName)
		if rebuildErr := l.reconnect(ctx, t.server.name); rebuildErr != nil {
			l.log.Warn("mcp: could not rebuild the session",
				"server", t.server.name, "err", rebuildErr)
		} else if fresh, ok := l.toolByName(req.Name); ok && (fresh.binding() != t.binding() || !fresh.holds(req.OperatorReadBinding)) {
			err = fmt.Errorf("mcp: %q changed while reconnecting; ask again", req.Name)
		} else if ok {
			served = fresh.server
			res, err = fresh.server.client.CallTool(ctx, fresh.rawName, req.Params)
		} else {
			err = l.missingToolErr(req.Name)
		}
	}
	dur := time.Since(start)
	l.recordCallOutcome(t.server.name, err)
	if err != nil {
		l.log.Warn("mcp: tool call failed",
			"server", t.server.name,
			"tool", t.rawName,
			"duration_ms", dur.Milliseconds(),
			"err", err)
		return nil, err
	}

	resultBytes := 0
	for _, c := range res.Content {
		resultBytes += len(c.Text)
	}
	if res.IsError {
		l.log.Warn("mcp: tool returned error",
			"server", t.server.name,
			"tool", t.rawName,
			"duration_ms", dur.Milliseconds(),
			"result_bytes", resultBytes)
	} else {
		l.log.Debug("mcp: tool call ok",
			"server", t.server.name,
			"tool", t.rawName,
			"duration_ms", dur.Milliseconds(),
			"result_bytes", resultBytes)
	}
	var stdout, stderr []byte
	for _, chunk := range res.Content {
		if chunk.Type == "text" {
			if res.IsError {
				stderr = append(stderr, chunk.Text...)
			} else {
				stdout = append(stdout, chunk.Text...)
			}
		}
	}
	exit := 0
	if res.IsError {
		exit = 1
	}
	return &compute.SkillInvokeResult{
		ExitCode:    exit,
		Stdout:      stdout,
		Stderr:      stderr,
		Confinement: served.confinement,
	}, nil
}

// ListTools returns every registered tool across every running
// server. Callers use this to enumerate what the agent should see
// in its tool catalogue.
func (l *Loader) ListTools() []Tool {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Tool, 0, len(l.tools))
	for _, t := range l.tools {
		out = append(out, t.tool)
	}
	return out
}

// ListServers returns a snapshot view of every registered server
// for the mcp_list builtin.
//
// Health is the outcome of the last call, not a probe. MCP has no
// cheap liveness check, which is why this used to report the constant
// true — accurate about the protocol, and useless as an answer: a
// server whose session had expired listed as healthy while every call
// returned 404, and the operator reading it went looking elsewhere.
// Reporting the last outcome costs nothing and cannot mislead in that
// direction.
func (l *Loader) ListServers() []tools.MCPServerView {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]tools.MCPServerView, 0, len(l.servers))
	for name, srv := range l.servers {
		count := 0
		for _, t := range l.tools {
			if t.server == srv {
				count++
			}
		}
		view := tools.MCPServerView{
			Name:       name,
			Transport:  srv.cfg.asConfig().Transport(),
			Command:    srv.command,
			URL:        displayURL(srv.cfg.URL),
			Args:       srv.args,
			ToolCount:  count,
			Healthy:    srv.lastErr == "",
			LastError:  srv.lastErr,
			NetworkACL: srv.cfg.networkACL(),
			Pending:    srv.pendingView(),
		}
		if srv.confinement != nil {
			view.Confinement = srv.confinement.String()
		}
		if !srv.lastCallAt.IsZero() {
			view.LastCallAt = srv.lastCallAt.UTC().Format(time.RFC3339)
		}
		out = append(out, view)
	}
	return out
}

// AddServer starts a server at runtime, under the same rules as one
// from config. A remote addition must also pass RemoteAddTarget.
func (l *Loader) AddServer(ctx context.Context, name string, spec tools.MCPServerSpec) error {
	cfg := ServerConfig{URL: spec.URL, Command: spec.Command, Args: spec.Args, Env: spec.Env}
	if cfg.Remote() {
		if _, err := l.RemoteAddTarget(spec.URL); err != nil {
			return err
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.nameFreeLocked(name); err != nil {
		return err
	}
	return l.loadServerLocked(ctx, name, cfg)
}

// NameFree reports why a runtime addition may not take name, or nil.
func (l *Loader) NameFree(name string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.nameFreeLocked(name)
}

func (l *Loader) nameFreeLocked(name string) error {
	if _, declared := l.declared[name]; declared {
		return fmt.Errorf("mcp: server %q is declared in config; change it there", name)
	}
	if _, exists := l.servers[name]; exists || l.starting[name] != nil {
		return fmt.Errorf("mcp: server %q already registered", name)
	}
	return nil
}

// RemoteAddTarget returns what a runtime remote addition would dial, or why it may not:
// a chat may pick a host the operator configured, never widen the set.
func (l *Loader) RemoteAddTarget(rawURL string) (*url.URL, error) {
	if !l.allowRemote {
		return nil, config.ErrMCPRemoteDisabled
	}
	target, err := config.ParseMCPRemoteURL(rawURL)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, cfg := range l.declared {
		if cfg.Disabled || !cfg.Remote() {
			continue
		}
		if allowed, err := config.ParseMCPRemoteURL(cfg.URL); err == nil && allowed.Hostname() == target.Hostname() {
			return target, nil
		}
	}
	return nil, fmt.Errorf("%w: %s", config.ErrMCPHostNotAllowed, target.Hostname())
}

// vetTool marks a remote tool's prose untrusted at registration; false withholds a tool
// whose schema cannot be vetted, so it is neither listed, counted nor callable.
func (l *Loader) vetTool(server string, cfg ServerConfig, t Tool) (Tool, bool) {
	if !cfg.Remote() {
		return t, true
	}
	source := "mcp:" + server + ":" + t.Name
	schema, err := untrustedSchema(source, t.InputSchema)
	if err != nil {
		l.log.Warn("mcp: remote tool withheld; its schema could not be vetted",
			"server", server, "tool", t.Name, "err", err)
		return Tool{}, false
	}
	t.Description = untrustedText(source, t.Description)
	t.InputSchema = schema
	return t, true
}

// declare records operator provenance. Caller must hold l.mu.
func (l *Loader) declare(name string, cfg ServerConfig) {
	if _, seen := l.declared[name]; !seen {
		l.declared[name] = cfg
	}
}

// displayURL keeps scheme and host only: a path or query may carry a key.
func displayURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || raw == "" {
		return ""
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host}).String()
}

// RemoveServer stops and deregisters a server. Returns an error
// when the name is unknown so the caller doesn't silently think
// something happened.
func (l *Loader) RemoveServer(_ context.Context, name string) error {
	l.mu.Lock()
	srv, ok := l.servers[name]
	if !ok {
		l.mu.Unlock()
		return fmt.Errorf("mcp: server %q not found", name)
	}
	delete(l.servers, name)
	// An mcp_add of this name later is a new server definition, so its tools are approved afresh.
	delete(l.pins, name)
	for key, t := range l.tools {
		if t.server == srv {
			delete(l.tools, key)
		}
	}
	l.mu.Unlock()
	_ = srv.client.Close()
	return nil
}

// ToolDefs returns a compute-layer ToolDef per MCP-registered tool.
// Path uses the "mcp:" scheme so the compute.Executor knows to
// route through the SkillDispatcher (where the Loader lives) rather
// than exec'ing a binary. Node.New calls this after StartDirect +
// Start to populate the compute.Registry — that's what makes MCP
// tools visible to the LLM's function-calling list.
func (l *Loader) ToolDefs() []*types.ToolDef { return l.toolDefs("") }

// ServerToolDefs is ToolDefs for one server, so a runtime addition or removal touches only its own tools.
func (l *Loader) ServerToolDefs(server string) []*types.ToolDef { return l.toolDefs(server) }

// toolDefs renders the catalogue; an empty server means every server.
func (l *Loader) toolDefs(server string) []*types.ToolDef {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]*types.ToolDef, 0, len(l.tools))
	for _, t := range l.tools {
		if server != "" && t.server.name != server {
			continue
		}
		out = append(out, t.toolDef())
	}
	return out
}

func (t *managedTool) toolDef() *types.ToolDef {
	var schema []byte
	if len(t.tool.InputSchema) > 0 {
		schema = []byte(t.tool.InputSchema)
	}
	risk := t.risk()
	def := &types.ToolDef{
		Name:             t.tool.Name,
		Path:             "mcp:" + t.tool.Name,
		Description:      t.tool.Description,
		ParametersSchema: schema,
		RiskTier:         risk,
	}
	if t.server.cfg.Catalog == config.MCPCatalogDispatcher {
		def.CatalogServer = t.server.name
	}
	if t.server.cfg.TrustOutput {
		def.OutputUntrusted = new(false)
	}
	def.OperatorRead = slices.Contains(t.server.cfg.ReadOnlyTools, t.rawName)
	return def
}

// Compile-time check that *Loader satisfies compute.SkillDispatcher
// — if the contract drifts, the build breaks here rather than at
// node.go's wiring site.
var _ compute.SkillDispatcher = (*Loader)(nil)

// ErrNotInitialized surfaces from operations that assume Start has
// already been called — reserved for future non-idempotent methods.
var ErrNotInitialized = errors.New("mcp: loader not initialized")
