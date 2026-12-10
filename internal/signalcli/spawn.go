package signalcli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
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

// signalRequire are the mechanisms signal-cli must get or not start. Without
// the private root, its /proc grant would be the host's.
var signalRequire = []string{sandbox.MechLandlock, sandbox.MechUserNS, sandbox.MechNetNS, sandbox.MechNetFilter, sandbox.MechPrivateRoot}

// SpawnConfig is how signal-cli is started.
type SpawnConfig struct {
	// Install is signal-cli as ResolveInstall resolved it, once: the
	// same paths Protect registered.
	Install Install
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
	if !filepath.IsAbs(cfg.Install.Command) {
		return nil, errors.New("signal-cli: no resolved install; call ResolveInstall")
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
		policy, err := spawnPolicy(cfg.Install, cfg.DataDir, cfg.Protection)
		if err != nil {
			return nil, fmt.Errorf("signal-cli sandbox policy: %w", err)
		}
		// The resolved executable, never the configured name: a link to
		// it, in a directory a tool can write, could be repointed between
		// starts.
		cmd := exec.Command(cfg.Install.Command, args...)
		cmd.Env = spawnEnv(cfg.DataDir, cfg.Install.JavaHome)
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
func spawnPolicy(inst Install, dataDir string, holder *sandbox.Protection) (*sandbox.Policy, error) {
	base := sandbox.SubprocessPolicy{ExecDirs: inst.execDirs(), Isolated: true}.Build()
	base.Mounts = slices.DeleteFunc(base.Mounts, func(m sandbox.PolicyMount) bool { return m.Path == "/tmp" })
	base.Mounts = append(base.Mounts, sandbox.PolicyMount{Path: dataDir, Read: true, Write: true})
	// The JVM finds its libraries through /proc/self/exe. The private root gives it a /proc of its own PID namespace.
	base.Mounts = append(base.Mounts, sandbox.PolicyMount{Path: "/proc", Read: true})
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

// Install is signal-cli as resolved once, every symlink followed: the
// executable, the tree it runs from and the Java it runs on. Protect
// registers these paths and ExecSpawner runs them, so a link repointed
// afterwards, in a directory a tool can write, changes neither.
type Install struct {
	Command string
	// Root is the install root: the release's bin/signal-cli runs java
	// against ../lib.
	Root string
	// JavaHome is the Java the start script runs, from JAVA_HOME or the
	// java on PATH; empty when there is none, as for a native build.
	JavaHome string
}

// ResolveInstall resolves command, or DefaultCommand when empty, looked up
// on PATH, and the Java it will run, to real paths.
func ResolveInstall(command string) (Install, error) {
	if command == "" {
		command = DefaultCommand
	}
	path, err := exec.LookPath(command)
	if err != nil {
		return Install{}, fmt.Errorf("signal-cli: %w", err)
	}
	if path, err = filepath.Abs(path); err != nil {
		return Install{}, fmt.Errorf("signal-cli: %w", err)
	}
	if path, err = filepath.EvalSymlinks(path); err != nil {
		return Install{}, fmt.Errorf("signal-cli: %w", err)
	}
	root := filepath.Dir(path)
	if filepath.Base(root) == "bin" {
		root = filepath.Dir(root)
	}
	javaHome, err := resolveJavaHome()
	if err != nil {
		return Install{}, err
	}
	return Install{Command: path, Root: root, JavaHome: javaHome}, nil
}

// resolveJavaHome is JAVA_HOME's real path, or the home of the java on
// PATH, which the start script would otherwise look up itself at each
// start, through PATH.
func resolveJavaHome() (string, error) {
	if home := os.Getenv("JAVA_HOME"); home != "" {
		if !filepath.IsAbs(home) {
			return "", fmt.Errorf("JAVA_HOME %q is not absolute", home)
		}
		resolved, err := filepath.EvalSymlinks(home)
		if err != nil {
			return "", fmt.Errorf("JAVA_HOME: %w", err)
		}
		return resolved, nil
	}
	java, err := exec.LookPath("java")
	if err != nil {
		return "", nil
	}
	if java, err = filepath.Abs(java); err != nil {
		return "", nil
	}
	if java, err = filepath.EvalSymlinks(java); err != nil {
		return "", nil
	}
	if bin := filepath.Dir(java); filepath.Base(bin) == "bin" {
		return filepath.Dir(bin), nil
	}
	return "", nil
}

// execDirs are the trees signal-cli runs code from, beyond the system's.
func (inst Install) execDirs() []string {
	dirs := []string{inst.Root}
	if inst.JavaHome != "" {
		dirs = append(dirs, inst.JavaHome)
	}
	return dirs
}

// Protect registers with the sandbox what no tool may be granted while
// the channel runs: dataDir, which holds the keys, in any way; and, for
// writing, everything signal-cli executes from (its executable, install
// root, Java, the system's executables and libraries) and wherever a
// link in its library directory or its Java leads. A tool able to write
// any of them could put its own code in signal-cli's place, inside the
// sandbox that holds the keys and reaches Signal. Pass it as
// SpawnConfig.Protection, and release it once the channel stops.
func Protect(inst Install, dataDir string) (*sandbox.Protection, error) {
	policy, err := spawnPolicy(inst, dataDir, nil)
	if err != nil {
		return nil, err
	}
	var noWrite []string
	add := func(path string) {
		if _, err := os.Stat(path); err == nil && !slices.Contains(noWrite, path) {
			noWrite = append(noWrite, path)
		}
	}
	add(inst.Command)
	for _, m := range policy.Mounts {
		if m.Exec {
			add(m.Path)
		}
	}
	for _, dir := range inst.runtimeDirs() {
		targets, err := linkTargets(dir)
		if err != nil {
			return nil, err
		}
		for _, t := range targets {
			add(t)
		}
	}
	return sandbox.Protect("the Signal channel", []string{dataDir}, noWrite)
}

// runtimeDirs are the trees signal-cli loads code from, walked for links
// that lead out of them: its library directory and its Java. Not the
// install root, which for a launcher installed straight into a shared
// prefix such as /usr/local is that whole prefix, other software and all.
func (inst Install) runtimeDirs() []string {
	var dirs []string
	if lib := filepath.Join(inst.Root, "lib"); isDir(lib) {
		dirs = append(dirs, lib)
	}
	if inst.JavaHome != "" {
		dirs = append(dirs, inst.JavaHome)
	}
	return dirs
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// readable fails for a tree signal-cli loads from that lobslaw's user
// cannot list: no link in it could be checked.
func readable(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("signal-cli install: %w", err)
	}
	return f.Close()
}

// linkTargets is where each symlink under dir leads, outside dir: a JDK
// links its configuration out to /etc, for one. dir itself must be
// readable. A directory below it that lobslaw's user cannot search is
// skipped: signal-cli, running as the same user, can reach nothing under
// it, by name or otherwise. One it can search but not list is refused:
// signal-cli could still open what is in it by name, links included.
func linkTargets(dir string) ([]string, error) {
	if err := readable(dir); err != nil {
		return nil, err
	}
	var out []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path != dir && errors.Is(err, fs.ErrPermission) {
				if !searchable(path) {
					return fs.SkipDir
				}
				return fmt.Errorf("%s can be searched but not listed, so links signal-cli may follow in it cannot be checked; make it readable, or not searchable, by this user: %w", path, err)
			}
			return err
		}
		if d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		target, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil // dangling: nothing to protect
		}
		if rel, err := filepath.Rel(dir, target); err != nil || !filepath.IsLocal(rel) {
			out = append(out, target)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("signal-cli install %s: %w", dir, err)
	}
	return out, nil
}

// spawnEnv is all of the node's environment signal-cli sees. HOME and
// XDG_CONFIG_HOME point into the data directory so no config file
// elsewhere can redirect the account or its data, and the JVM keeps its
// temporary files there too.
func spawnEnv(dataDir, javaHome string) []string {
	env := []string{
		"HOME=" + dataDir,
		"XDG_CONFIG_HOME=" + filepath.Join(dataDir, "config"),
		"JAVA_TOOL_OPTIONS=-Djava.io.tmpdir=" + filepath.Join(dataDir, jvmTmpDir) + " -XX:-UsePerfData",
	}
	// Resolved, so the start script runs this Java and not whatever a
	// link or PATH names at the time.
	if javaHome != "" {
		env = append(env, "JAVA_HOME="+javaHome)
	}
	for _, name := range []string{"PATH", "LANG"} {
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
