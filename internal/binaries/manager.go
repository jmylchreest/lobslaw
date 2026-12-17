package binaries

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"

	"github.com/jmylchreest/lobslaw/pkg/textutil"
)

// Manager installs a binary using one specific package-manager-style
// channel. The Registry maps Manager.Name() → implementation.
type Manager interface {
	// Name returns the canonical name ("apt", "brew", ...).
	Name() string

	// Hosts returns the upstream hostnames this manager will hit.
	// Used to seed the smokescreen "binaries-install" egress role.
	// May depend on the spec (e.g. curl-sh's host is the URL host).
	Hosts(spec InstallSpec) []string

	// Available reports whether this manager can run on the current
	// host (binary present in PATH; OS matches; etc.).
	Available(ctx context.Context) bool

	// UserMode reports whether the manager writes only into the
	// user's home directory and never needs root. False for apt,
	// pacman, dnf, apk; true for brew, pipx, uvx, npm, cargo,
	// go-install. curl-sh is reported per-call by the spec's Sudo
	// flag (the script itself decides what it touches).
	UserMode() bool

	// Install runs the install. Returns nil on success. The runner
	// is responsible for writing stdout/stderr to slog and for
	// honouring ctx cancellation.
	Install(ctx context.Context, spec InstallSpec, runner ProcessRunner, log *slog.Logger) error
}

// Bootstrappable is implemented by managers that can install
// themselves via a known curl-sh installer. When the Satisfier hits
// "manager X is unavailable" and X implements Bootstrappable, the
// operator can opt into auto-bootstrap by passing
// SatisfyOptions.BootstrapMissingManagers=true. The Bootstrap method
// runs the manager's official installer; on success, the next
// Manager.Available(ctx) check should return true and the original
// install retries.
//
// Bootstrappers are intentionally per-manager rather than a generic
// "auto-install anything" hook — each declares its own pinned URL +
// checksum so we don't accept arbitrary curl-sh URLs at runtime.
type Bootstrappable interface {
	// BootstrapURL returns the upstream installer script URL +
	// hostname (for egress allowlisting). Returned even when the
	// manager is already installed — the URL is metadata, not a
	// trigger to install.
	BootstrapURL() string

	// Bootstrap downloads the installer, verifies the checksum (when
	// declared), and runs it. After success the manager's binary
	// should be on PATH or under the satisfier's install prefix.
	Bootstrap(ctx context.Context, satisfier *Satisfier) error
}

// ProcessRunner is the seam tests stub. Production wiring uses the
// shellRunner below; tests replace with a recording runner.
type ProcessRunner interface {
	// Run invokes the named command and returns combined stdout +
	// stderr plus the exit code. Returns 0/nil only on actual
	// successful exec; non-zero exit is returned with the captured
	// output and a *exec.ExitError.
	Run(ctx context.Context, name string, args []string, env []string) (output string, err error)
}

// ShellRunner runs commands unsandboxed with exactly the env it is given.
type ShellRunner struct{}

// Run executes via os/exec.
func (ShellRunner) Run(ctx context.Context, name string, args []string, env []string) (string, error) {
	if env == nil {
		return "", errNilEnv
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// errNilEnv is returned when a caller passes a nil env, which exec would read as "inherit everything".
var errNilEnv = errors.New("binaries: nil installer env refused (a nil env inherits the node's secrets)")

// errSudoNotAllowed is returned when a spec requires sudo but the
// process can't elevate (running as non-root outside a passwordless
// sudo arrangement). Surfaces to the agent so the operator can fix.
var errSudoNotAllowed = errors.New("install requires sudo but lobslaw is not root and passwordless sudo is not configured")

// errManagerNotAvailable is returned when the manager binary isn't
// in PATH or the OS doesn't support it.
//
// Declared but not yet returned by any manager: today each manager
// signals this through Available() plus its own ad-hoc Install
// error text. Kept as the intended sentinel for that taxonomy rather
// than deleted, so the inconsistency stays visible.
var errManagerNotAvailable = errors.New("manager binary not available on this host") //nolint:unused // sentinel not yet adopted by the managers

// runManagerCmd is the typical "shell out to the manager" wrapper
// shared by the system managers (apt/pacman/dnf/apk). It honours sudo,
// passes args and the allowlisted env, and returns a tagged error.
func runManagerCmd(ctx context.Context, runner ProcessRunner, log *slog.Logger,
	managerName string, sudo bool, args []string,
) error {
	return runManagerCmdEnv(ctx, runner, log, managerName, sudo, args, installEnv("", nil))
}

func runManagerCmdEnv(ctx context.Context, runner ProcessRunner, log *slog.Logger,
	managerName string, sudo bool, args []string, env []string,
) error {
	if env == nil {
		return errNilEnv
	}
	bin := managerName
	finalArgs := args
	if sudo {
		runner = forPrivileged(runner)
		if err := ensureSudoAllowed(ctx, runner); err != nil {
			return err
		}
		bin = "sudo"
		finalArgs = append([]string{"-n", managerName}, args...)
	}
	log.Info("binaries: install", "manager", managerName, "args", args, "sudo", sudo)
	out, err := runner.Run(ctx, bin, finalArgs, env)
	if err != nil {
		log.Error("binaries: install failed",
			"manager", managerName, "err", err, "output", out)
		return fmt.Errorf("%s install: %w (output: %s)", managerName, err, textutil.Truncate(out, "…", maxErrorOutputRunes))
	}
	log.Info("binaries: install ok", "manager", managerName, "output", textutil.Truncate(out, "…", maxLogOutputRunes))
	return nil
}

// ensureSudoAllowed runs `sudo -n true` to verify passwordless sudo
// works without prompting. Fails fast with errSudoNotAllowed when
// it doesn't.
func ensureSudoAllowed(ctx context.Context, runner ProcessRunner) error {
	out, err := forPrivileged(runner).Run(ctx, "sudo", []string{"-n", "true"}, installEnv("", nil))
	if err != nil {
		return fmt.Errorf("%w: sudo -n probe: %v (output: %s)", errSudoNotAllowed, err, textutil.Truncate(out, "…", maxLogOutputRunes))
	}
	return nil
}
