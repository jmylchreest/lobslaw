package signalcli

import (
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
)

func TestSpawnPolicyWritesOnlyTheDataDirectory(t *testing.T) {
	t.Parallel()
	dataDir := filepath.Join(t.TempDir(), "signal")
	if err := PrepareDataDir(dataDir, nil); err != nil {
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
