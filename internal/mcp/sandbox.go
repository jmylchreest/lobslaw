package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/egress"
	"github.com/jmylchreest/lobslaw/internal/sandbox"
)

// serverPresets are the host paths every stdio server may use.
var serverPresets = []string{"system-libs", "system-certs", "dns", "tmp", "devices"}

// serverEnvNames are all of the node's environment a server sees: enough
// to find its runtime and its cache. HOME matters inside the user
// namespace, where the server is uid 0 and would otherwise look in root's.
var serverEnvNames = []string{"PATH", "HOME"}

// launcherState is what a package launcher writes and runs packages from.
type launcherState struct {
	// cache maps each variable that moves a directory of the launcher's
	// state to its place under the server's own cache directory.
	cache []cacheVar
	// runtime are the host's own runtime trees under HOME. A server may
	// read and execute them, never write them.
	runtime []string
}

type cacheVar struct{ env, sub string }

var (
	npmState = launcherState{cache: []cacheVar{{"npm_config_cache", "npm"}}}
	bunState = launcherState{
		cache:   []cacheVar{{"BUN_INSTALL_CACHE_DIR", "bun"}},
		runtime: []string{".bun/bin"},
	}
	uvState = launcherState{cache: []cacheVar{
		{"UV_CACHE_DIR", "uv/cache"},
		{"UV_TOOL_DIR", "uv/tools"},
		{"UV_TOOL_BIN_DIR", "uv/bin"},
		{"UV_PYTHON_INSTALL_DIR", "uv/python"},
	}}
)

// launcherStates are keyed by command name. Servers started another way get
// no cache.
var launcherStates = map[string]*launcherState{
	"npx": &npmState, "npm": &npmState,
	"bunx": &bunState, "bun": &bunState,
	"uvx": &uvState, "uv": &uvState,
}

// serverCache is one server's private launcher state. Nothing outside a
// sandbox ever executes from it, and no other server can reach it.
type serverCache struct {
	dir     string
	env     []string
	runtime []string
}

// Network ACL states shown by mcp_list.
const (
	networkACLEnforced = "enforced"
	networkACLAdvisory = "advisory"
)

// networkACL says whether this server's networks list binds it.
func (cfg ServerConfig) networkACL() string {
	switch {
	case cfg.Remote():
		return ""
	case cfg.NetworkIsolation:
		return networkACLEnforced
	case len(cfg.Networks) > 0:
		return networkACLAdvisory
	}
	return ""
}

// spawnStdio starts a stdio server under its sandbox policy and returns
// what the sandbox applied. A refusal or an install error fails the start.
func (l *Loader) spawnStdio(ctx context.Context, name string, cfg ServerConfig, env []string) (Transport, *sandbox.EnforcementReport, error) {
	cache, err := l.serverCache(name, cfg.Command)
	if err != nil {
		return nil, nil, err
	}
	var (
		transport Transport
		rep       *sandbox.EnforcementReport
	)
	err = l.inNamespaces(name, cfg, func(hostNS bool) error {
		cmd := exec.CommandContext(context.WithoutCancel(ctx), cfg.Command, cfg.Args...)
		policy, envNames, err := l.serverPolicy(name, cfg, cache, hostNS, cmd.Path)
		if err != nil {
			return fmt.Errorf("sandbox policy: %w", err)
		}
		cmd.Env = l.serverEnv(name, envNames, env, cache, cfg.NetworkIsolation)
		conf, err := l.confine(cmd, name, cfg, policy)
		if err != nil {
			return err
		}
		t, err := NewStdioTransport(cmd)
		// On every path: reading it also releases the report pipe.
		r := conf.Report()
		if err != nil {
			return err
		}
		if err := r.Err(); err != nil {
			_ = t.Close()
			return fmt.Errorf("sandbox: %w", err)
		}
		if r.Error != "" {
			_ = t.Close()
			return fmt.Errorf("sandbox: %s", r.Error)
		}
		sandbox.WarnDegraded(l.log, egress.MCPRole(name), r)
		transport, rep = t, &r
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return transport, rep, nil
}

// inNamespaces runs try with user, PID and IPC namespaces, which keep a
// server from signalling the node and the rest of its user where Landlock
// has no signal scope. A host that refuses them gets the node's own
// namespaces instead, said once per server. [sandbox] require
// user_namespaces refuses that fallback: Apply does, because the fallback
// policy does not ask for them. try builds a fresh command each call.
func (l *Loader) inNamespaces(name string, cfg ServerConfig, try func(hostNS bool) error) error {
	// An isolated server always has namespaces, so there is nothing to fall back to.
	if cfg.NetworkIsolation {
		return try(false)
	}
	cause := "this host does not allow unprivileged user namespaces"
	if l.userNamespaces() {
		err := try(false)
		if !userNamespaceRefused(err) {
			return err
		}
		cause = err.Error()
	}
	err := try(true)
	if err == nil {
		l.warned.Warn(l.log, "host namespaces\x00"+name,
			"mcp: stdio server runs in lobslaw's own user, PID and IPC namespaces because the host refused new ones; without the Landlock signal scope (ABI 6) it can signal lobslaw and every process of its user",
			"server", name, "cause", cause)
	}
	return err
}

// userNamespacesUsable is false only on a Linux host that switches them
// off; elsewhere Apply decides what runs.
func userNamespacesUsable() bool {
	r := sandbox.Probe()
	return r.OS != "linux" || r.UserNamespacesSupported
}

// userNamespaceRefused is what a host that blocks user namespaces answers
// a clone with: Ubuntu's AppArmor policy, Docker's default seccomp
// profile and the Debian sysctl all give EPERM, and some LSMs EACCES.
func userNamespaceRefused(err error) bool {
	return errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES)
}

// serverPolicy is the policy a stdio server runs under, and the names
// of the node's environment variables it may see. An operator's
// policy.d/mcp/<name>.toml extends the default as it does shell_command's.
func (l *Loader) serverPolicy(name string, cfg ServerConfig, cache serverCache, hostNS bool, commands ...string) (*sandbox.Policy, []string, error) {
	execDirs := make([]string, len(commands))
	for i, c := range commands {
		execDirs[i] = filepath.Dir(c)
	}
	base := sandbox.SubprocessPolicy{ExecDirs: execDirs, Isolated: cfg.NetworkIsolation, HostNamespaces: hostNS}.Build()
	for _, dir := range cache.runtime {
		base.Mounts = append(base.Mounts, sandbox.PolicyMount{Path: dir, Read: true, Exec: true})
	}
	if cache.dir != "" {
		base.Mounts = append(base.Mounts, sandbox.PolicyMount{Path: cache.dir, Read: true, Write: true, Exec: true})
	}
	resolved, err := base.WithPresets(serverPresets...)
	if err != nil {
		return nil, nil, err
	}
	p, envNames := &resolved, serverEnvNames
	if l.operatorPolicy != nil {
		if op := l.operatorPolicy(name); op != nil {
			if p, err = p.Extend(op); err != nil {
				return nil, nil, fmt.Errorf("policy.d/%s/%s.toml: %w", sandbox.MCPSubdir, name, err)
			}
			if op.EnvWhitelist != nil {
				envNames = op.EnvWhitelist
			}
		}
	}
	return p, envNames, p.Validate()
}

// serverCache creates the cache directories the launchers among commands
// need, under this server's own directory in the node's cache root.
// Created here because a missing path gets no Landlock rule, and the
// confined launcher could not create it under the root.
//
// Each launcher is pointed at its directory by the variable it documents.
// A server writes only its own directory, so it can neither rewrite
// another server's packages nor plant what a later step would run.
func (l *Loader) serverCache(name string, commands ...string) (serverCache, error) {
	var picked []*launcherState
	for _, c := range commands {
		if lc := launcherStates[filepath.Base(c)]; lc != nil && !slices.Contains(picked, lc) {
			picked = append(picked, lc)
		}
	}
	if len(picked) == 0 {
		return serverCache{}, nil
	}
	if l.cacheDir == "" {
		return serverCache{}, fmt.Errorf("%s needs a private cache, which needs data_dir", commands[0])
	}
	if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
		return serverCache{}, fmt.Errorf("server name %q cannot name a cache directory", name)
	}
	c := serverCache{dir: filepath.Join(l.cacheDir, name)}
	home, homeErr := os.UserHomeDir()
	for _, lc := range picked {
		for _, v := range lc.cache {
			dir := filepath.Join(c.dir, v.sub)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return serverCache{}, err
			}
			c.env = append(c.env, v.env+"="+dir)
		}
		if homeErr == nil {
			for _, r := range lc.runtime {
				c.runtime = append(c.runtime, filepath.Join(home, r))
			}
		}
	}
	return c, nil
}

// serverEnv is everything a server or its install command sees: never
// the node's own environment, which holds its secrets. The cache's
// variables come before the configured env, which may override them
// only with a policy.d grant for wherever it points.
func (l *Loader) serverEnv(name string, names, configured []string, cache serverCache, isolated bool) []string {
	env := append(compute.ParentEnv(names), cache.env...)
	env = append(env, configured...)
	return append(env, l.proxyEnv(egress.MCPRole(name), isolated)...)
}

// confine applies p to cmd. Off Linux nothing is enforceable: a server
// asking for isolation fails, and any other starts unconfined, said once.
func (l *Loader) confine(cmd *exec.Cmd, name string, cfg ServerConfig, p *sandbox.Policy) (*sandbox.Confinement, error) {
	conf, err := l.apply(cmd, p)
	switch {
	case err == nil:
		return conf, nil
	case !errors.Is(err, sandbox.ErrUnsupportedPlatform):
		return nil, fmt.Errorf("sandbox: %w", err)
	case cfg.NetworkIsolation:
		return nil, fmt.Errorf("network_isolation needs Linux: %w", err)
	}
	l.warned.Warn(l.log, "unconfined\x00"+name,
		"mcp: stdio server starts unconfined; this platform has no sandbox (sandbox_mode = none)", "server", name)
	return nil, nil
}
