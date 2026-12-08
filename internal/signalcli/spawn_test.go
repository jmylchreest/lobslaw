package signalcli

import (
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
)

func TestSpawnPolicyWritesOnlyTheDataDirectory(t *testing.T) {
	t.Parallel()
	dataDir, err := PrepareDataDir(filepath.Join(t.TempDir(), "signal"), nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := spawnPolicy(Install{Command: "/opt/signal-cli/bin/signal-cli", Root: "/opt/signal-cli"}, dataDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Grants are held as real paths.
	if dataDir, err = filepath.EvalSymlinks(dataDir); err != nil {
		t.Fatal(err)
	}
	if !p.Namespaces.Network || !p.NetworkFilter || p.NetworkAllowDNS {
		t.Fatalf("network namespace %v, filter %v, dns %v: signal-cli must reach the network only through the relay",
			p.Namespaces.Network, p.NetworkFilter, p.NetworkAllowDNS)
	}
	if !p.NoNewPrivs {
		t.Fatal("NoNewPrivs off")
	}
	for _, m := range []string{sandbox.MechLandlock, sandbox.MechUserNS, sandbox.MechNetNS, sandbox.MechNetFilter} {
		if !slices.Contains(p.Require, m) {
			t.Errorf("%s not required; signal-cli would start without it", m)
		}
	}
	for _, m := range p.Mounts {
		if m.Write && m.Path != dataDir && !strings.HasPrefix(m.Path, "/dev/") {
			t.Errorf("writable grant %q besides the data directory", m.Path)
		}
		if m.Path == "/tmp" {
			t.Errorf("/tmp granted; tools share it")
		}
	}
	if !p.AllowsPath(dataDir, sandbox.AccessRW) {
		t.Error("data directory not writable")
	}
}

// The release's bin/signal-cli runs java against ../lib, so the install
// root is granted, not just the script's directory, and so is the Java.
func TestResolveInstallFindsTheRootAndJava(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	command := filepath.Join(root, "signal-cli-0.14.11", "bin", "signal-cli")
	java := filepath.Join(root, "jvm", "java-25")
	writeExecutable(t, command)
	writeExecutable(t, filepath.Join(java, "bin", "java"))
	t.Setenv("JAVA_HOME", java)
	inst, err := ResolveInstall(command)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Install{Command: command, Root: filepath.Join(root, "signal-cli-0.14.11"), JavaHome: java}); inst != want {
		t.Fatalf("install %+v, want %+v", inst, want)
	}
	if got := inst.execDirs(); !slices.Equal(got, []string{inst.Root, java}) {
		t.Fatalf("exec dirs %q", got)
	}
	// Without JAVA_HOME, the java on PATH, so the start script cannot look
	// up another one later.
	t.Setenv("JAVA_HOME", "")
	t.Setenv("PATH", filepath.Join(java, "bin"))
	if inst, err = ResolveInstall(command); err != nil || inst.JavaHome != java {
		t.Fatalf("install %+v, %v; want Java from PATH at %s", inst, err, java)
	}
}

func writeExecutable(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// signal-cli sees none of the node's environment beyond what it needs to
// start: never the node's secrets, never a config path that could point
// it at another account.
func TestSpawnEnvCarriesNothingOfTheNodes(t *testing.T) {
	t.Setenv("LOBSLAW_SECRET", "s3cret")
	t.Setenv("SIGNAL_CLI_CONFIG", "/etc/evil.json")
	t.Setenv("JAVA_HOME", "/opt/link-to-some-java")
	env := spawnEnv("/var/lib/lobslaw/signal", "/usr/lib/jvm/java-25")
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "HOME", "XDG_CONFIG_HOME", "JAVA_TOOL_OPTIONS", "PATH", "JAVA_HOME", "LANG":
		default:
			t.Errorf("environment carries %s", name)
		}
	}
	if !slices.Contains(env, "HOME=/var/lib/lobslaw/signal") {
		t.Errorf("HOME not the data directory: %q", env)
	}
	if !slices.Contains(env, "JAVA_HOME=/usr/lib/jvm/java-25") || slices.Contains(env, "JAVA_HOME=/opt/link-to-some-java") {
		t.Errorf("JAVA_HOME is not the resolved Java: %q", env)
	}
}

func TestJVMProxyURLMarksTheRelayMode(t *testing.T) {
	t.Parallel()
	u, err := url.Parse(jvmProxyURL("unix:///run/lobslaw/egress.sock?role=gateway%2Fsignal&secret=abc"))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get(sandbox.RelayJVMParam) != "1" || q.Get("role") != "gateway/signal" || q.Get("secret") != "abc" || u.Path != "/run/lobslaw/egress.sock" {
		t.Fatalf("url %s", u)
	}
}

func TestExecSpawnerNeedsSignalCLI(t *testing.T) {
	t.Parallel()
	if _, err := ResolveInstall("/nonexistent/signal-cli"); err == nil {
		t.Fatal("resolved a missing signal-cli")
	}
	if _, err := ExecSpawner(SpawnConfig{DataDir: "/d"}); err == nil {
		t.Fatal("started without a resolved install")
	}
}

// There is no unconfined fallback on any platform: a sandbox that cannot
// apply means signal-cli does not start.
func TestExecSpawnerRefusesWhenTheSandboxCannotApply(t *testing.T) {
	t.Parallel()
	dataDir, err := PrepareDataDir(filepath.Join(t.TempDir(), "signal"), nil)
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for name, apply := range map[string]func(*exec.Cmd, *sandbox.Policy) (*sandbox.Confinement, error){
		"no sandbox on this platform": func(*exec.Cmd, *sandbox.Policy) (*sandbox.Confinement, error) {
			return nil, sandbox.ErrUnsupportedPlatform
		},
		"a required mechanism missing": func(*exec.Cmd, *sandbox.Policy) (*sandbox.Confinement, error) {
			return nil, &sandbox.RefusedError{Mechanism: sandbox.MechLandlock}
		},
	} {
		spawn, err := ExecSpawner(SpawnConfig{Install: Install{Command: self, Root: filepath.Dir(self)}, DataDir: dataDir, ProxyURL: "unix:///run/egress.sock?role=r&secret=s", Apply: apply, Log: discard})
		if err != nil {
			t.Fatal(err)
		}
		if child, err := spawn(t.Context(), LinkArgs(dataDir)); err == nil {
			child.Kill()
			t.Errorf("%s: signal-cli started", name)
		}
	}
	// And the real sandbox, wherever this runs: off Linux it cannot apply.
	if runtime.GOOS != "linux" {
		spawn, err := ExecSpawner(SpawnConfig{Install: Install{Command: self, Root: filepath.Dir(self)}, DataDir: dataDir, ProxyURL: "unix:///run/egress.sock?role=r&secret=s", Log: discard})
		if err != nil {
			t.Fatal(err)
		}
		if child, err := spawn(t.Context(), LinkArgs(dataDir)); err == nil {
			child.Kill()
			t.Error("signal-cli started unconfined")
		}
	}
}

// No tool may be granted the keys at all, nor write to signal-cli, its
// install root or the Java it runs on: either would let a tool's code run
// as signal-cli, beside the keys. Not parallel: protections are
// process-wide.
func TestProtectCoversTheKeysAndWhatSignalCLIRuns(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	install := filepath.Join(root, "opt", "signal-cli")
	java := filepath.Join(root, "jvm")
	for _, d := range []string{filepath.Join(install, "bin"), java} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	command := filepath.Join(install, "bin", "signal-cli")
	if err := os.WriteFile(command, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JAVA_HOME", java)
	dataDir, err := PrepareDataDir(filepath.Join(root, "signal"), nil)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := ResolveInstall(command)
	if err != nil {
		t.Fatal(err)
	}
	protection, err := Protect(inst, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer protection.Release()

	grant := func(path string, write bool) *sandbox.Policy {
		return &sandbox.Policy{Mounts: []sandbox.PolicyMount{{Path: path, Read: true, Write: write, Exec: !write}}}
	}
	for _, p := range []*sandbox.Policy{grant(dataDir, false), grant(root, false), grant(install, true), grant(command, true), grant(java, true)} {
		if err := sandbox.CheckProtected(p); !errors.Is(err, sandbox.ErrProtected) {
			t.Errorf("granting %s (write %v): err = %v, want it refused", p.Mounts[0].Path, p.Mounts[0].Write, err)
		}
	}
	for _, p := range []*sandbox.Policy{grant(install, false), grant(java, false)} {
		if err := sandbox.CheckProtected(p); err != nil {
			t.Errorf("read and exec of %s refused: %v", p.Mounts[0].Path, err)
		}
	}
	own, err := spawnPolicy(inst, dataDir, protection)
	if err != nil {
		t.Fatal(err)
	}
	if err := sandbox.CheckProtected(own); err != nil {
		t.Fatalf("signal-cli's own policy refused: %v", err)
	}
}

// The configured signal-cli is a link in a directory a tool can write,
// and so is JAVA_HOME. A tool that repoints them after the channel has
// registered its protection changes nothing: what runs, its Java and
// what is protected are the paths resolved at the start, and a link out
// of the install tree is protected where it leads. Not parallel:
// protections are process-wide.
func TestARepointedLinkCannotChangeWhatRuns(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(root, "opt", "signal-cli")
	evil := filepath.Join(root, "evil")
	java := filepath.Join(root, "jvm", "java-25")
	outside := filepath.Join(root, "etc", "java-25")
	writeExecutable(t, filepath.Join(real, "bin", "signal-cli"))
	writeExecutable(t, filepath.Join(evil, "bin", "signal-cli"))
	writeExecutable(t, filepath.Join(java, "bin", "java"))
	writeExecutable(t, filepath.Join(evil, "jvm", "bin", "java"))
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(java, "conf")); err != nil {
		t.Fatal(err)
	}
	toolDir := filepath.Join(root, "tool-writable")
	if err := os.Mkdir(toolDir, 0o777); err != nil {
		t.Fatal(err)
	}
	link, javaLink := filepath.Join(toolDir, "signal-cli"), filepath.Join(toolDir, "java")
	if err := os.Symlink(filepath.Join(real, "bin", "signal-cli"), link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(java, javaLink); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JAVA_HOME", javaLink)
	dataDir, err := PrepareDataDir(filepath.Join(root, "signal"), nil)
	if err != nil {
		t.Fatal(err)
	}
	install, err := ResolveInstall(link)
	if err != nil {
		t.Fatal(err)
	}
	protection, err := Protect(install, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer protection.Release()

	// The tool repoints both links.
	for l, target := range map[string]string{link: filepath.Join(evil, "bin", "signal-cli"), javaLink: filepath.Join(evil, "jvm")} {
		if err := os.Remove(l); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, l); err != nil {
			t.Fatal(err)
		}
	}

	var (
		ran    string
		env    []string
		policy *sandbox.Policy
	)
	stop := errors.New("stop before starting")
	spawn, err := ExecSpawner(SpawnConfig{
		Install: install, DataDir: dataDir, ProxyURL: "unix:///run/egress.sock?role=r&secret=s", Protection: protection, Log: discard,
		Apply: func(cmd *exec.Cmd, p *sandbox.Policy) (*sandbox.Confinement, error) {
			ran, env, policy = cmd.Path, cmd.Env, p
			return nil, stop
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := spawn(t.Context(), LinkArgs(dataDir)); !errors.Is(err, stop) {
		t.Fatalf("spawn = %v", err)
	}
	if want := filepath.Join(real, "bin", "signal-cli"); ran != want {
		t.Errorf("ran %s after the link was repointed, want %s", ran, want)
	}
	if !slices.Contains(env, "JAVA_HOME="+java) {
		t.Errorf("JAVA_HOME follows the repointed link: %q", env)
	}
	for _, m := range policy.Mounts {
		if m.Exec && strings.HasPrefix(m.Path, evil) {
			t.Errorf("signal-cli may execute %s, where the links now lead", m.Path)
		}
	}
	for _, path := range []string{real, java, outside} {
		p := &sandbox.Policy{Mounts: []sandbox.PolicyMount{{Path: path, Read: true, Write: true}}}
		if err := sandbox.CheckProtected(p); !errors.Is(err, sandbox.ErrProtected) {
			t.Errorf("a tool may be granted write to %s: %v", path, err)
		}
	}
}

// signal-cli installed straight into a shared prefix, as with a launcher
// at /usr/local/bin/signal-cli, shares that prefix with other software,
// some of it unreadable to lobslaw's user. Registration looks only at
// what signal-cli runs from, so an unrelated unreadable directory there
// does not stop the channel; a path signal-cli itself needs that cannot
// be read still does. Not parallel: protections are process-wide.
func TestProtectIgnoresUnrelatedUnreadableDirsInASharedPrefix(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory, so nothing here is unreadable")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	prefix := filepath.Join(root, "usr", "local")
	command := filepath.Join(prefix, "bin", "signal-cli")
	writeExecutable(t, command)
	writeExecutable(t, filepath.Join(prefix, "lib", "signal-cli-0.14.11.jar"))
	unreadable := func(dir string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, "inside"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	}
	unreadable(filepath.Join(prefix, "somethingelse"))          // a sibling of signal-cli's tree
	unreadable(filepath.Join(prefix, "lib", "another-package")) // another package's libraries
	t.Setenv("JAVA_HOME", "")
	t.Setenv("PATH", "/nonexistent")
	dataDir, err := PrepareDataDir(filepath.Join(root, "signal"), nil)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := ResolveInstall(command)
	if err != nil {
		t.Fatal(err)
	}
	protection, err := Protect(inst, dataDir)
	if err != nil {
		t.Fatalf("an unrelated unreadable directory stopped registration: %v", err)
	}
	var ran string
	stop := errors.New("stop before starting")
	spawn, err := ExecSpawner(SpawnConfig{
		Install: inst, DataDir: dataDir, ProxyURL: "unix:///run/egress.sock?role=r&secret=s", Protection: protection, Log: discard,
		Apply: func(cmd *exec.Cmd, p *sandbox.Policy) (*sandbox.Confinement, error) {
			ran = cmd.Path
			return nil, errors.Join(stop, sandbox.CheckProtected(p))
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Stopped by the stand-in, not refused by its own protection.
	if _, err := spawn(t.Context(), LinkArgs(dataDir)); !errors.Is(err, stop) || errors.Is(err, sandbox.ErrProtected) {
		t.Fatalf("spawn = %v", err)
	}
	if ran != command {
		t.Fatalf("ran %q, want %q", ran, command)
	}
	protection.Release()

	// signal-cli's own library directory, unreadable, still refuses.
	lib := filepath.Join(prefix, "lib")
	if err := os.Chmod(lib, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(lib, 0o755) })
	if p, err := Protect(inst, dataDir); err == nil {
		p.Release()
		t.Fatal("registered with signal-cli's own libraries unreadable")
	}
}

// A native build runs from a launcher its user may only execute: Protect
// resolves and registers it without reading it.
func TestProtectAcceptsAnExecuteOnlyNativeLauncher(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file, so nothing here is execute-only")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// The test binary, as a native executable that runs and exits.
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	command := filepath.Join(root, "opt", "signal-cli", "bin", "signal-cli")
	if err := os.MkdirAll(filepath.Dir(command), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(command, self, 0o100); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(command, "-test.run=^$").CombinedOutput(); err != nil {
		t.Fatalf("the execute-only launcher does not run: %v\n%s", err, out)
	}
	t.Setenv("JAVA_HOME", "")
	t.Setenv("PATH", "/nonexistent")
	dataDir, err := PrepareDataDir(filepath.Join(root, "signal"), nil)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := ResolveInstall(command)
	if err != nil {
		t.Fatal(err)
	}
	protection, err := Protect(inst, dataDir)
	if err != nil {
		t.Fatalf("an execute-only launcher stopped registration: %v", err)
	}
	defer protection.Release()
	grant := &sandbox.Policy{Mounts: []sandbox.PolicyMount{{Path: command, Read: true, Write: true}}}
	if err := sandbox.CheckProtected(grant); !errors.Is(err, sandbox.ErrProtected) {
		t.Fatalf("a write grant to the launcher: %v, want it refused", err)
	}
}

// A directory in signal-cli's libraries that its user may search but not
// list can still hold what signal-cli loads, by name, so its links cannot
// be checked: Protect refuses. One its user cannot search at all is
// unreachable, by signal-cli too, and is skipped.
func TestProtectRefusesALibraryDirItCanSearchButNotList(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root lists every directory, so nothing here is unlistable")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	install := filepath.Join(root, "opt", "signal-cli")
	command := filepath.Join(install, "bin", "signal-cli")
	writeExecutable(t, command)
	private := filepath.Join(install, "lib", "private")
	outside := filepath.Join(root, "outside", "extra.jar")
	writeExecutable(t, outside)
	if err := os.MkdirAll(private, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(private, "extra.jar")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(private, 0o755) })
	t.Setenv("JAVA_HOME", "")
	t.Setenv("PATH", "/nonexistent")
	dataDir, err := PrepareDataDir(filepath.Join(root, "signal"), nil)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := ResolveInstall(command)
	if err != nil {
		t.Fatal(err)
	}
	protect := func(mode os.FileMode) error {
		t.Helper()
		if err := os.Chmod(private, mode); err != nil {
			t.Fatal(err)
		}
		p, err := Protect(inst, dataDir)
		if err == nil {
			p.Release()
		}
		return err
	}
	if err := protect(0o100); err == nil || !strings.Contains(err.Error(), private) {
		t.Fatalf("search-only %s: Protect = %v, want it refused, naming the directory", private, err)
	}
	if err := protect(0); err != nil {
		t.Fatalf("unsearchable %s: Protect = %v, want it skipped", private, err)
	}
}
