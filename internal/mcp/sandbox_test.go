package mcp

import (
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/sandbox"
	"github.com/jmylchreest/lobslaw/internal/tools"
)

// fixtureServerScript answers each tools/call of its one tool, "run", with
// the output of the command in $1, kept to characters JSON needs no escape for.
const fixtureServerScript = `while IFS= read -r frame; do
id=$(printf '%s' "$frame" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
[ -n "$id" ] || continue
case "$frame" in
 *'"initialize"'*) printf '{"jsonrpc":"2.0","id":%s,"result":{"serverInfo":{"name":"fixture"}}}\n' "$id" ;;
 *'"tools/list"'*) printf '{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"run"}]}}\n' "$id" ;;
 *) out=$(sh -c "$1" 2>&1 | tr -cd 'A-Za-z0-9=:/._ -'); printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"%s"}]}}\n' "$id" "$out" ;;
esac
done`

// fixtureServer has no env of its own, the case that used to inherit the node's.
func fixtureServer(run string) ServerConfig {
	return ServerConfig{Command: "sh", Args: []string{"-c", fixtureServerScript, "fixture", run}}
}

// runFixture starts cfg as "fixture" and returns its one tool's output.
func runFixture(t *testing.T, l *Loader, cfg ServerConfig) (string, *compute.SkillInvokeResult) {
	t.Helper()
	if err := l.StartDirect(t.Context(), map[string]ServerConfig{"fixture": cfg}); err != nil {
		t.Fatal(err)
	}
	if !l.Has("fixture.run") {
		t.Fatal("fixture server did not start; see the log")
	}
	res, err := l.Invoke(t.Context(), compute.SkillInvokeRequest{Name: "fixture.run"})
	if err != nil {
		t.Fatal(err)
	}
	return string(res.Stdout), res
}

func loggingLoader(t *testing.T, cfg LoaderConfig) (*Loader, *syncBuffer) {
	t.Helper()
	logs := &syncBuffer{}
	cfg.Logger = slog.New(slog.NewTextHandler(logs, nil))
	l := NewLoader(cfg)
	t.Cleanup(func() { _ = l.Close() })
	return l, logs
}

// mountAt finds the rule for path as Resolve canonicalises it.
func mountAt(p *sandbox.Policy, path string) *sandbox.PolicyMount {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	for i := range p.Mounts {
		if p.Mounts[i].Path == path {
			return &p.Mounts[i]
		}
	}
	return nil
}

func TestDefaultServerPolicy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cacheRoot := t.TempDir()
	l := NewLoader(LoaderConfig{CacheDir: cacheRoot})
	bin := t.TempDir()
	cache, err := l.serverCache("srv", "npx")
	if err != nil {
		t.Fatal(err)
	}
	p, envNames, err := l.serverPolicy("srv", ServerConfig{Command: "npx"}, cache, false, filepath.Join(bin, "npx"))
	if err != nil {
		t.Fatal(err)
	}
	// User, PID and IPC keep it from signalling the node where Landlock has no scope.
	if !p.Namespaces.User || !p.Namespaces.PID || !p.Namespaces.IPC || !p.NoNewPrivs {
		t.Errorf("namespaces = %+v, no_new_privs = %v", p.Namespaces, p.NoNewPrivs)
	}
	if host, _, err := l.serverPolicy("srv", ServerConfig{Command: "npx"}, cache, true, filepath.Join(bin, "npx")); err != nil || host.Namespaces.Enabled() {
		t.Errorf("the host-namespace fallback still has namespaces: %+v, %v", host, err)
	}
	if p.NetworkFilter || p.Namespaces.Network {
		t.Error("a server that did not ask for isolation got a network namespace")
	}
	for path, want := range map[string]sandbox.PolicyMount{
		bin:                             {Read: true, Exec: true},
		"/tmp":                          {Read: true, Write: true},
		"/usr":                          {Read: true, Exec: true},
		"/dev/null":                     {Read: true, Write: true},
		filepath.Join(cacheRoot, "srv"): {Read: true, Write: true, Exec: true},
	} {
		got := mountAt(p, path)
		if got == nil || got.Read != want.Read || got.Write != want.Write || got.Exec != want.Exec {
			t.Errorf("%s: mount = %+v, want %+v", path, got, want)
		}
	}
	npmCache := filepath.Join(cacheRoot, "srv", "npm")
	if _, err := os.Stat(npmCache); err != nil {
		t.Errorf("the npx cache was not created: %v", err)
	}
	if !slices.Equal(cache.env, []string{"npm_config_cache=" + npmCache}) {
		t.Errorf("cache env = %v", cache.env)
	}
	if mountAt(p, filepath.Join(home, ".npm")) != nil || mountAt(p, filepath.Join(home, ".cache", "uv")) != nil || mountAt(p, home) != nil {
		t.Errorf("npx was granted the shared home caches, another launcher's, or all of HOME: %+v", p.Mounts)
	}
	if !slices.Equal(envNames, []string{"PATH", "HOME"}) {
		t.Errorf("env names = %v", envNames)
	}
	if !p.Requests(sandbox.MechLandlock) || !p.Requests(sandbox.MechSeccomp) {
		t.Error("the default does not ask for Landlock and seccomp")
	}
}

// Each launcher is pointed at the server's own directory, and the host's
// runtime tree is readable and executable but never writable.
func TestServerCacheIsPrivateAndRuntimeIsReadOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := t.TempDir()
	l := NewLoader(LoaderConfig{CacheDir: root})

	uv, err := l.serverCache("a", "uvx", "uv")
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"UV_CACHE_DIR", "UV_TOOL_DIR", "UV_TOOL_BIN_DIR", "UV_PYTHON_INSTALL_DIR"} {
		if !slices.ContainsFunc(uv.env, func(kv string) bool {
			return strings.HasPrefix(kv, v+"="+filepath.Join(root, "a")+string(filepath.Separator))
		}) {
			t.Errorf("%s does not point under the server's directory: %v", v, uv.env)
		}
	}

	// A path that does not exist gets no rule.
	if err := os.MkdirAll(filepath.Join(home, ".bun", "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	bun, err := l.serverCache("b", "bunx")
	if err != nil {
		t.Fatal(err)
	}
	if bun.dir != filepath.Join(root, "b") || bun.dir == uv.dir {
		t.Errorf("servers share a cache: %q, %q", bun.dir, uv.dir)
	}
	p, _, err := l.serverPolicy("b", ServerConfig{Command: "bunx"}, bun, false, "/usr/bin/bunx")
	if err != nil {
		t.Fatal(err)
	}
	runtime := mountAt(p, filepath.Join(home, ".bun", "bin"))
	if bun.runtime == nil || runtime == nil || !runtime.Read || !runtime.Exec || runtime.Write {
		t.Errorf("bun runtime mount = %+v, want read and execute only", runtime)
	}
	if mountAt(p, filepath.Join(home, ".bun")) != nil {
		t.Error("the whole bun tree was granted")
	}

	if c, err := l.serverCache("c", "sh"); err != nil || c.dir != "" || c.env != nil {
		t.Errorf("a non-launcher got a cache: %+v, %v", c, err)
	}
	for _, name := range []string{"..", ".", "a/b", ""} {
		if _, err := l.serverCache(name, "npx"); err == nil {
			t.Errorf("name %q was accepted for a cache directory", name)
		}
	}
	if _, err := NewLoader(LoaderConfig{}).serverCache("a", "npx"); err == nil {
		t.Error("a launcher server got a cache with no cache root")
	}
}

func TestIsolatedServerPolicy(t *testing.T) {
	p, _, err := NewLoader(LoaderConfig{}).serverPolicy("srv", ServerConfig{Command: "uvx", NetworkIsolation: true}, serverCache{}, false, "/usr/bin/uvx")
	if err != nil {
		t.Fatal(err)
	}
	if !p.Namespaces.Network || !p.Namespaces.User || !p.NetworkFilter || p.NetworkAllowDNS {
		t.Errorf("isolated policy = %+v", p)
	}
}

func TestOperatorPolicyExtendsTheDefault(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	// Canonical, as the policy.d loader writes mounts.
	extra, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var asked []string
	l := NewLoader(LoaderConfig{OperatorPolicy: func(server string) *sandbox.Policy {
		asked = append(asked, server)
		return &sandbox.Policy{
			Mounts:       []sandbox.PolicyMount{{Path: extra, Read: true}},
			Namespaces:   sandbox.NamespaceSet{User: true, PID: true},
			Seccomp:      sandbox.SeccompPolicy{Deny: []string{"getppid"}},
			EnvWhitelist: []string{"LANG"},
		}
	}})
	p, envNames, err := l.serverPolicy("srv", ServerConfig{Command: "sh"}, serverCache{}, false, "/bin/sh")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(asked, []string{"srv"}) {
		t.Errorf("operator policy looked up for %v", asked)
	}
	if mountAt(p, extra) == nil || mountAt(p, "/tmp") == nil || mountAt(p, "/usr") == nil {
		t.Errorf("mounts = %+v, want the default's and the operator's", p.Mounts)
	}
	if !slices.Contains(p.Seccomp.Deny, "getppid") || !slices.Contains(p.Seccomp.Deny, "ptrace") {
		t.Errorf("seccomp = %v, want the default list plus getppid", p.Seccomp.Deny)
	}
	if !p.Namespaces.User || !p.Namespaces.PID {
		t.Errorf("an operator file's namespaces were not added: %+v", p.Namespaces)
	}
	if !slices.Equal(envNames, []string{"LANG"}) {
		t.Errorf("env names = %v, want the operator's whitelist", envNames)
	}
}

func TestOperatorPolicyWithUnenforceableControlsFailsStart(t *testing.T) {
	l := NewLoader(LoaderConfig{OperatorPolicy: func(string) *sandbox.Policy { return &sandbox.Policy{MemoryLimitMB: 64} }})
	defer func() { _ = l.Close() }()
	err := l.AddServer(t.Context(), "srv", toolsSpec(fixtureServer("echo x")))
	if err == nil || !strings.Contains(err.Error(), "policy.d/mcp/srv.toml") {
		t.Fatalf("err = %v, want the policy file named", err)
	}
}

// A server sees PATH, HOME and what its config gives it: never the rest
// of the node's environment, even with no env and no proxy configured.
func TestServerEnvironmentIsNotInherited(t *testing.T) {
	t.Setenv("LOBSLAW_MCP_PARENT_SECRET", "leaked")
	l, _ := loggingLoader(t, LoaderConfig{})
	l.apply = noSandbox
	out, _ := runFixture(t, l, fixtureServer(`echo "secret=${LOBSLAW_MCP_PARENT_SECRET:-unset} path=${PATH:+set} home=${HOME:+set}"`))
	if out != "secret=unset path=set home=set" {
		t.Errorf("server saw %q", out)
	}
	// The install command was the other place the node's environment leaked.
	cmdEnv := l.serverEnv("x", serverEnvNames, nil, serverCache{}, false)
	if cmdEnv == nil || slices.ContainsFunc(cmdEnv, func(kv string) bool { return strings.HasPrefix(kv, "LOBSLAW_MCP_PARENT_SECRET=") }) {
		t.Errorf("install env = %q; nil inherits everything", cmdEnv)
	}
}

func TestServerProxyFollowsIsolation(t *testing.T) {
	var gotRole string
	var gotIsolated bool
	l := NewLoader(LoaderConfig{ProxyURL: func(role string, isolated bool) string {
		gotRole, gotIsolated = role, isolated
		return "http://proxy.test"
	}})
	env := l.serverEnv("gh", nil, []string{"A=b"}, serverCache{}, true)
	if gotRole != "mcp/gh" || !gotIsolated || !slices.Contains(env, "HTTPS_PROXY=http://proxy.test") || !slices.Contains(env, "A=b") {
		t.Errorf("role %q isolated %v env %q", gotRole, gotIsolated, env)
	}
}

// noSandbox stands in for sandbox.Apply where a test is about the loader.
func noSandbox(*exec.Cmd, *sandbox.Policy) (*sandbox.Confinement, error) { return nil, nil }

func TestApplyRunsOnEveryStartIncludingReconnect(t *testing.T) {
	l, _ := loggingLoader(t, LoaderConfig{})
	var policies []*sandbox.Policy
	l.apply = func(_ *exec.Cmd, p *sandbox.Policy) (*sandbox.Confinement, error) {
		policies = append(policies, p)
		return nil, nil
	}
	runFixture(t, l, fixtureServer("echo x"))
	if err := l.reconnect(t.Context(), "fixture"); err != nil {
		t.Fatal(err)
	}
	if len(policies) != 2 || policies[1] == nil || !policies[1].NoNewPrivs {
		t.Fatalf("Apply calls = %d (%+v), want one per spawn", len(policies), policies)
	}
}

// namespaceHost stands in for sandbox.Apply on a host that answers a user
// namespace with startErr: the command it is given cannot start whenever
// the policy asks for one, and runs plainly otherwise. It records each policy.
func namespaceHost(t *testing.T, l *Loader, startErr error) *[]*sandbox.Policy {
	t.Helper()
	blocked := filepath.Join(t.TempDir(), "not-executable")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var seen []*sandbox.Policy
	l.userNamespaces = func() bool { return true }
	l.apply = func(cmd *exec.Cmd, p *sandbox.Policy) (*sandbox.Confinement, error) {
		seen = append(seen, p)
		if p.Namespaces.User {
			switch {
			case errors.Is(startErr, syscall.EACCES):
				cmd.Path = blocked
			case errors.Is(startErr, syscall.ENOENT):
				cmd.Path = filepath.Join(t.TempDir(), "missing")
			}
		}
		return nil, nil
	}
	return &seen
}

// M3: a server shares the node's PID namespace unless it gets its own,
// and below Landlock ABI 6 nothing else keeps it off the node. A host that
// refuses user namespaces still starts it, in the host's, said once.
func TestHostRefusingNamespacesFallsBackToTheHostsOnce(t *testing.T) {
	l, logs := loggingLoader(t, LoaderConfig{})
	seen := namespaceHost(t, l, syscall.EACCES)
	runFixture(t, l, fixtureServer("echo x"))
	if err := l.reconnect(t.Context(), "fixture"); err != nil {
		t.Fatal(err)
	}
	// Each start tries namespaces, then the host's on refusal.
	if len(*seen) != 4 || !(*seen)[0].Namespaces.User || (*seen)[1].Namespaces.Enabled() {
		t.Fatalf("policies = %+v, want namespaces first and the host's on refusal", *seen)
	}
	if n := strings.Count(logs.String(), "lobslaw's own user, PID and IPC namespaces"); n != 1 {
		t.Errorf("fallback WARN logged %d times:\n%s", n, logs)
	}
}

func TestHostWithoutUserNamespacesSkipsTheAttempt(t *testing.T) {
	l, logs := loggingLoader(t, LoaderConfig{})
	seen := namespaceHost(t, l, nil)
	l.userNamespaces = func() bool { return false }
	runFixture(t, l, fixtureServer("echo x"))
	if len(*seen) != 1 || (*seen)[0].Namespaces.Enabled() {
		t.Errorf("policies = %+v, want one, in the host's namespaces", *seen)
	}
	if !strings.Contains(logs.String(), "does not allow unprivileged user namespaces") {
		t.Errorf("no WARN naming the cause:\n%s", logs)
	}
}

// Anything but a refusal is the server's own failure, not a reason to run it with less.
func TestOtherStartFailuresDoNotFallBack(t *testing.T) {
	l, logs := loggingLoader(t, LoaderConfig{})
	seen := namespaceHost(t, l, syscall.ENOENT)
	if err := l.StartDirect(t.Context(), map[string]ServerConfig{"fixture": fixtureServer("echo x")}); err != nil {
		t.Fatal(err)
	}
	if l.Has("fixture.run") || len(*seen) != 1 || strings.Contains(logs.String(), "own user, PID and IPC") {
		t.Errorf("started=%v policies=%d\n%s", l.Has("fixture.run"), len(*seen), logs)
	}
}

// [sandbox] require user_namespaces: Apply refuses the host-namespace policy.
func TestRequiredUserNamespacesRefuseTheFallback(t *testing.T) {
	l, logs := loggingLoader(t, LoaderConfig{})
	seen := namespaceHost(t, l, syscall.EACCES)
	inner := l.apply
	l.apply = func(cmd *exec.Cmd, p *sandbox.Policy) (*sandbox.Confinement, error) {
		if !p.Namespaces.User {
			*seen = append(*seen, p)
			return nil, &sandbox.RefusedError{Mechanism: sandbox.MechUserNS}
		}
		return inner(cmd, p)
	}
	if err := l.StartDirect(t.Context(), map[string]ServerConfig{"fixture": fixtureServer("echo x")}); err != nil {
		t.Fatal(err)
	}
	if l.Has("fixture.run") || !strings.Contains(logs.String(), "user_namespaces is required") || strings.Contains(logs.String(), "own user, PID and IPC") {
		t.Errorf("a required-namespaces refusal was not honoured:\n%s", logs)
	}
}

// An isolated server's namespaces are the isolation, so there is no host fallback.
func TestIsolatedServerNeverFallsBackToTheHosts(t *testing.T) {
	l, _ := loggingLoader(t, LoaderConfig{})
	seen := namespaceHost(t, l, syscall.EACCES)
	cfg := fixtureServer("echo x")
	cfg.NetworkIsolation = true
	if err := l.StartDirect(t.Context(), map[string]ServerConfig{"fixture": cfg}); err != nil {
		t.Fatal(err)
	}
	if l.Has("fixture.run") || len(*seen) != 1 {
		t.Errorf("started=%v policies=%d, want one failed attempt", l.Has("fixture.run"), len(*seen))
	}
}

func TestRefusedSandboxFailsStart(t *testing.T) {
	l, _ := loggingLoader(t, LoaderConfig{})
	l.apply = func(*exec.Cmd, *sandbox.Policy) (*sandbox.Confinement, error) {
		return nil, &sandbox.RefusedError{Mechanism: sandbox.MechLandlock}
	}
	err := l.AddServer(t.Context(), "srv", toolsSpec(fixtureServer("echo x")))
	if err == nil || !strings.Contains(err.Error(), "landlock is required") {
		t.Fatalf("err = %v, want a refusal naming landlock", err)
	}
	if len(l.ListServers()) != 0 {
		t.Error("a refused server was registered")
	}
}

// D7: networks without isolation loads, warns once, and lists as advisory.
func TestNetworksWithoutIsolationIsAdvisory(t *testing.T) {
	l, logs := loggingLoader(t, LoaderConfig{})
	l.apply = noSandbox
	cfg := fixtureServer("echo x")
	cfg.Networks = []string{"api.example.test"}
	runFixture(t, l, cfg)
	if err := l.reconnect(t.Context(), "fixture"); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(logs.String(), "networks is advisory"); n != 1 {
		t.Errorf("advisory WARN logged %d times:\n%s", n, logs)
	}
	if !strings.Contains(logs.String(), "level=WARN") {
		t.Errorf("not at WARN:\n%s", logs)
	}
	views := l.ListServers()
	if len(views) != 1 || views[0].NetworkACL != "advisory" {
		t.Errorf("views = %+v", views)
	}
	for cfg, want := range map[*ServerConfig]string{
		{Command: "x", Networks: []string{"a.test"}, NetworkIsolation: true}: "enforced",
		{Command: "x"}:                         "",
		{URL: "https://a.test/sse"}:            "",
		{Command: "x", NetworkIsolation: true}: "enforced",
	} {
		if got := cfg.networkACL(); got != want {
			t.Errorf("%+v: network ACL %q, want %q", *cfg, got, want)
		}
	}
}

func TestInvokeCarriesTheSpawnReport(t *testing.T) {
	l, _ := loggingLoader(t, LoaderConfig{})
	_, res := runFixture(t, l, fixtureServer("echo x"))
	if res.Confinement == nil {
		t.Fatal("an MCP tool result carries no confinement, so its span has none")
	}
	if got := l.ListServers()[0].Confinement; got != res.Confinement.String() {
		t.Errorf("mcp_list confinement %q, invoke %q", got, res.Confinement.String())
	}
}

func toolsSpec(cfg ServerConfig) tools.MCPServerSpec {
	return tools.MCPServerSpec{Command: cfg.Command, Args: cfg.Args, Env: cfg.Env}
}

// A node that requires netns keeps an isolated server's install step
// isolated, so the requirement holds instead of refusing the server. Not
// parallel: it sets the node-wide requirement.
func TestRequiredNetNSKeepsTheInstallIsolated(t *testing.T) {
	t.Cleanup(func() { sandbox.SetRequired(nil) })
	for _, required := range []bool{false, true} {
		sandbox.SetRequired(nil)
		if required {
			sandbox.SetRequired([]string{sandbox.MechNetNS})
		}
		l, _ := loggingLoader(t, LoaderConfig{})
		l.userNamespaces = func() bool { return true }
		var install *sandbox.Policy
		l.apply = func(cmd *exec.Cmd, p *sandbox.Policy) (*sandbox.Confinement, error) {
			if slices.Contains(cmd.Args, "install-step") {
				install = p
			}
			return nil, nil
		}
		cfg := fixtureServer("echo x")
		cfg.NetworkIsolation = true
		cfg.Install = []string{"sh", "-c", "true", "install-step"}
		runFixture(t, l, cfg)
		if install == nil {
			t.Fatalf("required=%v: the install step was not confined", required)
		}
		if got := install.Requests(sandbox.MechNetNS); got != required {
			t.Errorf("required=%v: install requests netns = %v, want %v", required, got, required)
		}
	}
}
