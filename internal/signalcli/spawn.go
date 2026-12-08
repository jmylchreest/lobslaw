package signalcli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/jmylchreest/lobslaw/internal/egress"
	"github.com/jmylchreest/lobslaw/internal/sandbox"
)

// DefaultCommand is signal-cli's name on PATH.
const DefaultCommand = "signal-cli"

// jvmTmpDir is the JVM's temporary directory, under the data directory.
const jvmTmpDir = "tmp"

// signalPresets are the host paths signal-cli reads: its runtime and
// libraries, and the random devices the JVM seeds from. It needs no CA
// bundle (it pins Signal's own) and no resolver (the proxy resolves).
var signalPresets = []string{"system-libs", "devices"}

// signalRequire are the mechanisms signal-cli must get or not start.
var signalRequire = []string{sandbox.MechLandlock, sandbox.MechUserNS, sandbox.MechNetNS, sandbox.MechNetFilter}

// SpawnConfig is how signal-cli is started.
type SpawnConfig struct {
	// Command is signal-cli, a path or a name looked up on PATH; empty
	// is DefaultCommand.
	Command string
	DataDir string
	// ProxyURL is the egress socket URL for Role, as
	// SubprocessUDSProxyURL issues it. Required where the sandbox runs.
	ProxyURL string
	// Protection is what Protect registered for this channel; signal-cli's
	// own policy is the one allowed to grant it.
	Protection *sandbox.Protection
	// Apply confines the command; sandbox.Apply in production.
	Apply func(*exec.Cmd, *sandbox.Policy) (*sandbox.Confinement, error)
	Log   *slog.Logger
}

// ExecSpawner starts signal-cli confined: its own user, PID, IPC, UTS
// and network namespaces, Landlock with the data directory as its only
// writable path, and egress only through the relay to Role's hosts.
// Where any of that cannot apply, signal-cli does not start.
func ExecSpawner(cfg SpawnConfig) (Spawner, error) {
	path, err := resolveCommand(cfg.Command)
	if err != nil {
		return nil, err
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Apply == nil {
		cfg.Apply = sandbox.Apply
	}
	return func(_ context.Context, args []string) (*Child, error) {
		// The JVM's temporary directory; a missing path gets no Landlock rule.
		if err := os.MkdirAll(filepath.Join(cfg.DataDir, jvmTmpDir), dataDirMode); err != nil {
			return nil, err
		}
		// Built per start, after the data directory exists: Landlock
		// drops a rule for a path that is missing when it is resolved.
		policy, err := spawnPolicy(path, cfg.DataDir, cfg.Protection)
		if err != nil {
			return nil, fmt.Errorf("signal-cli sandbox policy: %w", err)
		}
		cmd := exec.Command(path, args...)
		cmd.Env = spawnEnv(cfg.DataDir)
		if cfg.ProxyURL == "" {
			return nil, errors.New("signal-cli runs in its own network namespace and reaches Signal only through the egress socket; set security.egress_uds_path")
		}
		cmd.Env = append(cmd.Env, egress.SubprocessProxyEnv(jvmProxyURL(cfg.ProxyURL))...)
		conf, err := cfg.Apply(cmd, policy)
		if err != nil {
			return nil, fmt.Errorf("sandbox: %w", err)
		}
		return startChild(cmd, conf, cfg.Log)
	}, nil
}

func startChild(cmd *exec.Cmd, conf *sandbox.Confinement, log *slog.Logger) (*Child, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	cmd.WaitDelay = StopGrace
	err = cmd.Start()
	// Read on every path: it also releases the report pipe.
	rep := conf.Report()
	if err != nil {
		return nil, fmt.Errorf("start: %w", err)
	}
	if err := rep.Err(); err != nil || rep.Error != "" {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if err == nil {
			err = errors.New(rep.Error)
		}
		return nil, fmt.Errorf("sandbox: %w", err)
	}
	sandbox.WarnDegraded(log, egress.SignalRole, rep)
	return &Child{
		Stdin:  stdin,
		Stdout: stdout,
		Stderr: stderr,
		Wait:   cmd.Wait,
		Kill:   func() { _ = cmd.Process.Signal(syscall.SIGKILL) },
	}, nil
}

// spawnPolicy reads and executes signal-cli's install tree and the JVM,
// and writes only the data directory. /tmp, which every tool shares, is
// left out: the JVM's temporary files go under the data directory, so no
// tool can swap the native library the JVM extracts before it loads it.
func spawnPolicy(command, dataDir string, holder *sandbox.Protection) (*sandbox.Policy, error) {
	base := sandbox.SubprocessPolicy{ExecDirs: execDirs(command), Isolated: true}.Build()
	base.Mounts = slices.DeleteFunc(base.Mounts, func(m sandbox.PolicyMount) bool { return m.Path == "/tmp" })
	base.Mounts = append(base.Mounts, sandbox.PolicyMount{Path: dataDir, Read: true, Write: true})
	// Refused, not degraded, if any of these cannot apply: they are what
	// keeps the keys and the control channel to signal-cli alone.
	base.Require = signalRequire
	p, err := base.WithPresets(signalPresets...)
	if err != nil {
		return nil, err
	}
	// The one policy that may grant what Protect registered.
	p.Holder = holder
	return &p, p.Validate()
}

// resolveCommand is signal-cli's absolute path: command, or
// DefaultCommand when empty, looked up on PATH.
func resolveCommand(command string) (string, error) {
	if command == "" {
		command = DefaultCommand
	}
	path, err := exec.LookPath(command)
	if err != nil {
		return "", fmt.Errorf("signal-cli: %w", err)
	}
	if path, err = filepath.Abs(path); err != nil {
		return "", fmt.Errorf("signal-cli: %w", err)
	}
	return path, nil
}

// Protect registers with the sandbox what no tool may be granted while
// the channel runs: dataDir, which holds the keys, in any way; and
// signal-cli's executable, its install root and JAVA_HOME for writing,
// through which a tool could put its own code in signal-cli's place,
// inside the sandbox that holds the keys and reaches Signal. Pass it as
// SpawnConfig.Protection, and release it once the channel stops.
func Protect(command, dataDir string) (*sandbox.Protection, error) {
	path, err := resolveCommand(command)
	if err != nil {
		return nil, err
	}
	noWrite := []string{path}
	for _, dir := range execDirs(path) {
		if _, err := os.Stat(dir); err == nil {
			noWrite = append(noWrite, dir)
		}
	}
	return sandbox.Protect("the Signal channel", []string{dataDir}, noWrite)
}

// execDirs grants the install root, not just the script's directory: the
// release's bin/signal-cli runs java against ../lib. JAVA_HOME, when the
// node has one, is where the start script finds java.
func execDirs(command string) []string {
	if resolved, err := filepath.EvalSymlinks(command); err == nil {
		command = resolved
	}
	dir := filepath.Dir(command)
	if filepath.Base(dir) == "bin" {
		dir = filepath.Dir(dir)
	}
	dirs := []string{dir}
	if home := os.Getenv("JAVA_HOME"); filepath.IsAbs(home) {
		dirs = append(dirs, home)
	}
	return dirs
}

// spawnEnv is all of the node's environment signal-cli sees. HOME and
// XDG_CONFIG_HOME point into the data directory so no config file
// elsewhere can redirect the account or its data, and the JVM keeps its
// temporary files there too.
func spawnEnv(dataDir string) []string {
	env := []string{
		"HOME=" + dataDir,
		"XDG_CONFIG_HOME=" + filepath.Join(dataDir, "config"),
		"JAVA_TOOL_OPTIONS=-Djava.io.tmpdir=" + filepath.Join(dataDir, jvmTmpDir) + " -XX:-UsePerfData",
	}
	for _, name := range []string{"PATH", "JAVA_HOME", "LANG"} {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return env
}

// jvmProxyURL marks an egress socket URL for the relay's JVM mode.
func jvmProxyURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	q.Set(sandbox.RelayJVMParam, "1")
	u.RawQuery = q.Encode()
	return u.String()
}
