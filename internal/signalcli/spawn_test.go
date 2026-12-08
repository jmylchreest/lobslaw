package signalcli

import (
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
	p, err := spawnPolicy("/opt/signal-cli/bin/signal-cli", dataDir)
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

func TestExecDirsGrantsTheInstallRoot(t *testing.T) {
	t.Setenv("JAVA_HOME", "/usr/lib/jvm/java-25")
	got := execDirs("/opt/signal-cli-0.14.11/bin/signal-cli")
	if !slices.Equal(got, []string{"/opt/signal-cli-0.14.11", "/usr/lib/jvm/java-25"}) {
		t.Fatalf("exec dirs %q", got)
	}
}

// signal-cli sees none of the node's environment beyond what it needs to
// start: never the node's secrets, never a config path that could point
// it at another account.
func TestSpawnEnvCarriesNothingOfTheNodes(t *testing.T) {
	t.Setenv("LOBSLAW_SECRET", "s3cret")
	t.Setenv("SIGNAL_CLI_CONFIG", "/etc/evil.json")
	env := spawnEnv("/var/lib/lobslaw/signal")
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
	if _, err := ExecSpawner(SpawnConfig{Command: "/nonexistent/signal-cli", DataDir: "/d"}); err == nil {
		t.Fatal("accepted a missing signal-cli")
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
		spawn, err := ExecSpawner(SpawnConfig{Command: self, DataDir: dataDir, ProxyURL: "unix:///run/egress.sock?role=r&secret=s", Apply: apply, Log: discard})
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
		spawn, err := ExecSpawner(SpawnConfig{Command: self, DataDir: dataDir, ProxyURL: "unix:///run/egress.sock?role=r&secret=s", Log: discard})
		if err != nil {
			t.Fatal(err)
		}
		if child, err := spawn(t.Context(), LinkArgs(dataDir)); err == nil {
			child.Kill()
			t.Error("signal-cli started unconfined")
		}
	}
}
