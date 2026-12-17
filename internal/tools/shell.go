package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/sandbox"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// shellDefaultTimeout is the default bounded run time. 30s is
// plenty for status/query commands; long-running ops need to
// specify timeout explicitly so the model is forced to think
// about whether a command should really run for minutes inside
// an agent turn.
const (
	shellDefaultTimeout = 30 * time.Second
	shellMaxTimeout     = 5 * time.Minute
	shellMaxOutputBytes = 256 * 1024
)

// ShellToolDef is separate from StdlibToolDefs because the risk
// tier is RiskIrreversible — a bash command can do anything in
// principle. What gates it is the per-command approval in
// shell_approval.go: every command is asked about, and the answer is
// remembered against that command rather than against the tool.
func ShellToolDef() *types.ToolDef {
	return &types.ToolDef{
		Name:        "shell_command",
		Path:        compute.BuiltinScheme + "shell_command",
		Description: fmt.Sprintf("Run a shell command and return stdout+stderr. Use sparingly. Commands the user has not already approved raise a confirmation they answer; ask for what you actually need rather than working around a pending approval. A small compiled-in floor (rm -rf /, fork bombs, mkfs, curl|sh) is refused outright and must not be retried or worked around. timeout_secs bounds the run (default %d, max %d). cwd is optional. Return value includes stdout, stderr, exit_code, and truncated flag if output exceeded %dKB.", int(shellDefaultTimeout/time.Second), int(shellMaxTimeout/time.Second), shellMaxOutputBytes/1024),
		ParametersSchema: []byte(fmt.Sprintf(`{
			"type": "object",
			"properties": {
				"command": {"type": "string", "description": "Full command string (passed via sh -c)."},
				"cwd": {"type": "string", "description": "Absolute path to run in. Default is server's workspace dir."},
				"timeout_secs": {"type": "integer", "description": "Wall-clock timeout (default %d, max %d)."}
			},
			"required": ["command"],
			"additionalProperties": false
		}`, int(shellDefaultTimeout/time.Second), int(shellMaxTimeout/time.Second))),
		// Derived rather than written into the sentence above, which
		// is where this list used to live. compute.disabled_tools can
		// switch any of them off, and a description recommending a tool
		// the model cannot call is one it keeps trying.
		RecommendTools: []string{"read_file", "list_files", "glob", "grep", "edit_file", "write_file"},
		RiskTier:       types.RiskIrreversible,
		// Output can come from any file or network source the command touches.
		OutputUntrusted: new(true),
	}
}

// RegisterShellBuiltin installs shell_command. Operators who
// don't want shell access simply don't register it via config
// (once that toggle lands); today it's always registered on
// compute-enabled nodes because the per-command approval gate in
// shell_approval.go asks about every command before it runs.
func RegisterShellBuiltin(b *Builtins, registry *Registry) error {
	return b.Register("shell_command", func(ctx context.Context, args map[string]string) ([]byte, int, error) {
		// Resolve at invocation time so the existing policy watcher can replace or remove it.
		return runShellCommand(ctx, args, registry.PolicyFor("shell_command"))
	})
}

// The substring denylist that used to live here is gone.
//
// It refused thirteen shapes — sudo, ssh, curl, wget, scp, dd, mkfs
// and friends — with no way to say yes to any of them, so the answer
// to "let me run this one ssh" was to edit this file. The per-command
// gate asks about everything instead, which subsumes it: an operator
// who wants sudo answers a prompt once rather than patching Go.
//
// It is not re-added as a promptable list on top, because a code
// branch that forced confirmation regardless would mean an exact
// grant on `sudo systemctl restart nginx` could never take effect —
// the original complaint wearing a new hat.
//
// The compiled-in floor below is a different thing and stays.

func shellCommandBuiltin(ctx context.Context, args map[string]string) ([]byte, int, error) {
	return runShellCommand(ctx, args, nil)
}

func runShellCommand(ctx context.Context, args map[string]string, operator *sandbox.Policy) ([]byte, int, error) {
	cmd := strings.TrimSpace(args["command"])
	if cmd == "" {
		return nil, 2, errors.New("shell_command: command is required")
	}
	// The compiled-in floor. Policy is operator-configurable all the
	// way down to "allow everything" and an approval can say yes to
	// anything policy would ask about, so this is the one layer that
	// is neither — checking it here as well as in the executor means a
	// future caller reaching the builtin directly still hits it.
	if err := policy.CheckCommand(cmd); err != nil {
		return nil, 2, err
	}
	if err := policy.CheckCommandPaths(cmd); err != nil {
		return nil, 2, err
	}
	// And again on the canonical form, because the floor matches text:
	// its filesystem-wipe pattern catches `rm -rf /` but not
	// `rm -rf '/'`, which is the same operation with quotes on. The
	// normaliser strips exactly that difference, so checking its output
	// closes the quoting bypass without teaching the floor about shell
	// syntax.
	if key, ok := compute.NormaliseCommand(cmd); ok && key != cmd {
		if err := policy.CheckCommand(key); err != nil {
			return nil, 2, err
		}
		if err := policy.CheckCommandPaths(key); err != nil {
			return nil, 2, err
		}
	}

	timeout := shellDefaultTimeout
	if raw := args["timeout_secs"]; raw != "" {
		var n int
		if _, err := fmt.Sscanf(raw, "%d", &n); err == nil && n > 0 {
			timeout = time.Duration(n) * time.Second
		}
	}
	if timeout > shellMaxTimeout {
		timeout = shellMaxTimeout
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	c := exec.CommandContext(runCtx, "/bin/sh", "-c", cmd)
	if cwd := strings.TrimSpace(args["cwd"]); cwd != "" {
		c.Dir = cwd
	}
	c.Env = []string{"PATH=" + strings.Join(shellPATH, ":"), "HOME=/tmp"}
	if operator != nil && operator.EnvWhitelist != nil {
		c.Env = compute.ParentEnv(operator.EnvWhitelist)
	}
	sbPolicy, err := buildShellPolicy(operator)
	if err != nil {
		return nil, 1, fmt.Errorf("shell_command: policy: %w", err)
	}
	conf, err := sandbox.Apply(c, sbPolicy)
	if err != nil {
		return nil, 1, fmt.Errorf("shell_command: sandbox apply: %w", err)
	}

	// Capture stdout + stderr separately regardless of exit code
	// so a successful command that wrote to stderr (lots of CLIs
	// do) still surfaces it to the model.
	var stdoutBuf, stderrBuf strings.Builder
	c.Stdout = &stdoutBuf
	c.Stderr = &stderrBuf
	_ = c.Run()
	rep := conf.Report()
	compute.RecordConfinement(ctx, rep)
	if err := rep.Err(); err != nil {
		return nil, 1, fmt.Errorf("shell_command: sandbox: %w", err)
	}
	stdout := []byte(stdoutBuf.String())
	stderr := []byte(stderrBuf.String())
	exitCode := 0
	if c.ProcessState != nil {
		exitCode = c.ProcessState.ExitCode()
	}

	stdoutOut, stdoutTrunc := capBytesMax(stdout, shellMaxOutputBytes)
	stderrOut, stderrTrunc := capBytesMax(stderr, shellMaxOutputBytes)

	out, _ := json.Marshal(map[string]any{
		"command":   cmd,
		"stdout":    string(stdoutOut),
		"stderr":    string(stderrOut),
		"exit_code": exitCode,
		"truncated": stdoutTrunc || stderrTrunc,
		"timed_out": errors.Is(runCtx.Err(), context.DeadlineExceeded),
	})
	return out, 0, nil
}

func capBytesMax(b []byte, max int) ([]byte, bool) {
	if len(b) <= max {
		return b, false
	}
	return b[:max], true
}

// shellPATH holds only directories shellSystemPaths lets the shell exec.
var shellPATH = []string{"/usr/bin", "/bin"}

// shellSystemPaths is the bare-minimum read-only set the shell needs
// regardless of operator mounts: the dynamic linker + libc, /usr/bin
// for shipped utilities, and /tmp for scratch. Without these the
// landlock'd shell can't even exec /bin/sh because it'd EACCES on
// /lib64/ld-linux-x86-64.so.2.
var shellSystemPaths = []sandbox.PolicyMount{
	{Path: "/lib", Read: true, Exec: true},
	{Path: "/lib64", Read: true, Exec: true},
	{Path: "/usr/lib", Read: true, Exec: true},
	{Path: "/usr/lib64", Read: true, Exec: true},
	{Path: "/usr/bin", Read: true, Exec: true},
	{Path: "/bin", Read: true, Exec: true},
	{Path: "/tmp", Read: true, Write: true},

	// Device nodes. Landlock denies anything unlisted, so without
	// these an ordinary `cmd 2>/dev/null` dies on EACCES and any TLS
	// handshake fails seeding from /dev/urandom. Mirrors the "devices"
	// preset; see its comment for what is excluded and why.
	{Path: "/dev/null", Read: true, Write: true},
	{Path: "/dev/zero", Read: true},
	{Path: "/dev/full", Read: true, Write: true},
	{Path: "/dev/random", Read: true},
	{Path: "/dev/urandom", Read: true},
	{Path: "/dev/shm", Read: true, Write: true},
}

// shellEtcPaths are the only /etc entries the shell reads, never /etc/lobslaw. DECISION: local, as installers need gitconfig, the shell needs localtime, and tools should not import binaries.
var shellEtcPaths = []string{
	"/etc/ssl", "/etc/ca-certificates", "/etc/pki", "/etc/resolv.conf", "/etc/hosts",
	"/etc/nsswitch.conf", "/etc/passwd", "/etc/group", "/etc/localtime",
}

var shellNoMountWarnOnce sync.Once

// shellMounts is the system floor, the read-only /etc entries and the storage mounts.
func shellMounts() []sandbox.PolicyMount {
	mounts := append([]sandbox.PolicyMount(nil), shellSystemPaths...)
	for _, p := range shellEtcPaths {
		mounts = append(mounts, sandbox.PolicyMount{Path: p, Read: true})
	}
	return append(mounts, LandlockMounts()...)
}

// buildShellPolicy returns the sandbox policy for shell_command,
// derived from the active storage mounts plus the shellSystemPaths
// floor and the current operator policy. Returns nil when neither mounts nor
// an operator policy are wired (test/dev), so existing
// integration tests that don't set up storage keep working.
func buildShellPolicy(operator *sandbox.Policy) (*sandbox.Policy, error) {
	if ShellUnconfined(operator) {
		shellNoMountWarnOnce.Do(func() {
			// One-time signal: the operator hasn't wired any storage
			// mounts so shell_command falls open. This is the right
			// behaviour for test setups; flag it so prod misconfig
			// doesn't pass silently.
			// Diagnostic warning to stderr; nothing useful to do if it fails.
			_, _ = fmt.Fprintln(stderrForLog(),
				"shell_command: no storage mounts active — Landlock sandbox skipped (test/dev mode)")
		})
		return nil, nil
	}
	policy := &sandbox.Policy{
		NoNewPrivs: true,
		Mounts:     shellMounts(),
	}
	if operator != nil {
		var err error
		if policy, err = policy.Extend(operator); err != nil {
			return nil, err
		}
	}
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	return policy, nil
}

// ShellUnconfined reports whether shell_command runs with no Landlock at
// all under operator, its policy.d policy or nil: no storage mount is
// active and no operator policy applies, so buildShellPolicy returns nil.
func ShellUnconfined(operator *sandbox.Policy) bool {
	return len(LandlockMounts()) == 0 && operator == nil
}

// ShellPolicy is the policy shell_command runs under with operator, its
// policy.d policy or nil: its system floor, the storage mounts and the
// operator's own grants. Nil when it would run unconfined, which
// ShellUnconfined reports.
func ShellPolicy(operator *sandbox.Policy) (*sandbox.Policy, error) {
	if ShellUnconfined(operator) {
		return nil, nil
	}
	return buildShellPolicy(operator)
}

// stderrForLog is the logging sink for the one-time shell-not-sandboxed
// warning. Centralised so tests can swap it; today it's just os.Stderr.
var stderrForLog = func() interface {
	Write(p []byte) (int, error)
} {
	return defaultStderr{}
}

type defaultStderr struct{}

func (defaultStderr) Write(p []byte) (int, error) {
	return fmt.Print(string(p))
}
