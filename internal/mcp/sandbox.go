package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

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

// launcherCaches are the directories under HOME each launcher writes and
// executes packages from. Servers started another way get none.
var launcherCaches = map[string][]string{
	"npx":  {".npm"},
	"npm":  {".npm"},
	"bunx": {".bun"},
	"bun":  {".bun"},
	"uvx":  {".cache/uv", ".local/share/uv"},
	"uv":   {".cache/uv", ".local/share/uv"},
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
	cmd := exec.CommandContext(context.WithoutCancel(ctx), cfg.Command, cfg.Args...)
	policy, envNames, err := l.serverPolicy(name, cfg, cmd.Path)
	if err != nil {
		return nil, nil, fmt.Errorf("sandbox policy: %w", err)
	}
	cmd.Env = l.serverEnv(name, envNames, env, cfg.NetworkIsolation)
	conf, err := l.confine(cmd, name, cfg, policy)
	if err != nil {
		return nil, nil, err
	}
	transport, err := NewStdioTransport(cmd)
	// On every path: reading it also releases the report pipe.
	rep := conf.Report()
	if err != nil {
		return nil, nil, err
	}
	if err := rep.Err(); err != nil {
		_ = transport.Close()
		return nil, nil, fmt.Errorf("sandbox: %w", err)
	}
	if rep.Error != "" {
		_ = transport.Close()
		return nil, nil, fmt.Errorf("sandbox: %s", rep.Error)
	}
	sandbox.WarnDegraded(l.log, egress.MCPRole(name), rep)
	return transport, &rep, nil
}

// serverPolicy is the policy a stdio server runs under, and the names
// of the node's environment variables it may see. An operator's
// policy.d/mcp/<name>.toml extends the default as it does shell_command's.
func (l *Loader) serverPolicy(name string, cfg ServerConfig, command string) (*sandbox.Policy, []string, error) {
	base := sandbox.SubprocessPolicy{ExecDirs: []string{filepath.Dir(command)}, Isolated: cfg.NetworkIsolation, HostNamespaces: true}.Build()
	caches, err := launcherCacheDirs(cfg.Command)
	if err != nil {
		return nil, nil, err
	}
	for _, dir := range caches {
		base.Mounts = append(base.Mounts, sandbox.PolicyMount{Path: dir, Read: true, Write: true, Exec: true})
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

// launcherCacheDirs creates and returns the launcher's cache
// directories. Created here because a missing path gets no Landlock
// rule, and the confined launcher could not create it under HOME.
func launcherCacheDirs(command string) ([]string, error) {
	rel := launcherCaches[filepath.Base(command)]
	if len(rel) == 0 {
		return nil, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("%s needs a home directory for its cache: %w", command, err)
	}
	dirs := make([]string, 0, len(rel))
	for _, r := range rel {
		dir := filepath.Join(home, r)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		dirs = append(dirs, dir)
	}
	return dirs, nil
}

// serverEnv is everything a server or its install command sees: never
// the node's own environment, which holds its secrets.
func (l *Loader) serverEnv(name string, names, configured []string, isolated bool) []string {
	env := append(compute.ParentEnv(names), configured...)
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
