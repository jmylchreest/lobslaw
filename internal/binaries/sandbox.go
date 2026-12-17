package binaries

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
)

// errNoInstallPrefix is returned when a user-mode install has no prefix to confine it to.
var errNoInstallPrefix = errors.New("binaries: installs need binary_install_prefix set, since only that tree is writable; set it or pre-install the tool")

// errSandboxUnavailable is returned when the install sandbox cannot be enforced on this host.
var errSandboxUnavailable = errors.New("binaries: install refused because it cannot be sandboxed on this host (Landlock is required); pre-install the tool instead")

// sandboxRunner is the production ProcessRunner: every command runs under installPolicy(prefix).
type sandboxRunner struct{ prefix string }

// Run executes name under Landlock with only the install prefix and scratch writable.
func (r sandboxRunner) Run(ctx context.Context, name string, args []string, env []string) (string, error) {
	if env == nil {
		return "", errNilEnv
	}
	if err := r.preflight(); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	// DECISION: start in <prefix>/home, since the node's own cwd is outside the policy and breaks tools that read ./go.mod.
	cmd.Dir = installHome(r.prefix)
	conf, err := sandbox.Apply(cmd, installPolicy(r.prefix))
	if err != nil {
		return "", fmt.Errorf("%w: %w", errSandboxUnavailable, err)
	}
	out, runErr := cmd.CombinedOutput()
	if err := conf.Report().Err(); err != nil {
		return string(out), fmt.Errorf("%w: %w", errSandboxUnavailable, err)
	}
	return string(out), runErr
}

// Privileged returns the unsandboxed runner used for sudo and system-manager installs.
func (sandboxRunner) Privileged() ProcessRunner { return ShellRunner{} }

// preflight reports a refusal before any download or process starts.
func (r sandboxRunner) preflight() error {
	if r.prefix == "" {
		return errNoInstallPrefix
	}
	if runtime.GOOS != "linux" {
		return errSandboxUnavailable
	}
	return nil
}

// preflightRunner is implemented by runners that can refuse before a bootstrap downloads anything.
type preflightRunner interface{ preflight() error }

// privilegedRunner is implemented by runners that split sandboxed and sudo execution.
type privilegedRunner interface{ Privileged() ProcessRunner }

// forPrivileged returns the runner sudo commands must use: sudo cannot run under NoNewPrivs and writes outside the prefix.
func forPrivileged(r ProcessRunner) ProcessRunner {
	if p, ok := r.(privilegedRunner); ok {
		return p.Privileged()
	}
	return r
}

// installEtcPaths are the only /etc entries installers may read: CA trust, name resolution and account lookups, never the node's /etc/lobslaw.
var installEtcPaths = []string{
	"/etc/ssl", "/etc/ca-certificates", "/etc/pki", "/etc/resolv.conf", "/etc/hosts",
	"/etc/nsswitch.conf", "/etc/passwd", "/etc/group", "/etc/gitconfig",
}

// installPolicy confines an installer: system trees read-only, the prefix and scratch writable, nothing of the node's data or config readable.
func installPolicy(prefix string) *sandbox.Policy {
	mounts := []sandbox.PolicyMount{
		{Path: "/usr", Read: true, Exec: true},
		{Path: "/bin", Read: true, Exec: true},
		{Path: "/sbin", Read: true, Exec: true},
		{Path: "/lib", Read: true, Exec: true},
		{Path: "/lib64", Read: true, Exec: true},
		{Path: "/opt", Read: true, Exec: true},
		{Path: "/dev/zero", Read: true},
		{Path: "/dev/random", Read: true},
		{Path: "/dev/urandom", Read: true},
		{Path: "/tmp", Read: true, Write: true},
		{Path: "/dev/null", Read: true, Write: true},
		{Path: "/dev/full", Read: true, Write: true},
		{Path: "/dev/shm", Read: true, Write: true},
		{Path: prefix, Read: true, Write: true, Exec: true},
	}
	for _, p := range installEtcPaths {
		mounts = append(mounts, sandbox.PolicyMount{Path: p, Read: true})
	}
	return &sandbox.Policy{
		NoNewPrivs: true,
		Require:    []string{sandbox.MechLandlock, sandbox.MechNoNewPrivs},
		Mounts:     mounts,
	}
}
