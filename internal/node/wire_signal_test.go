package node

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
	"github.com/jmylchreest/lobslaw/internal/signalcli"
	"github.com/jmylchreest/lobslaw/internal/singleton"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/pkg/types"

	"github.com/jmylchreest/lobslaw/pkg/config"
)

func TestSignalPathsDefaultUnderDataDirAndListToolGrants(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{}
	cfg.Cluster.DataDir = "/var/lib/lobslaw"
	cfg.Gateway.IncomingDir = "/srv/incoming"
	cfg.Storage.Mounts = []config.StorageMountConfig{{Label: "ws", Type: "local", Path: "/srv/workspace"}}
	dir, forbidden, err := SignalPaths(cfg, config.GatewayChannelConfig{Type: "signal"})
	if err != nil {
		t.Fatal(err)
	}
	if dir != filepath.Join("/var/lib/lobslaw", signalDataDirName) {
		t.Fatalf("data dir %q", dir)
	}
	for _, want := range []string{"/srv/incoming", "/srv/workspace", "/tmp", "/dev/shm", filepath.Join("/var/lib/lobslaw", mcpCacheDirName)} {
		if !slices.Contains(forbidden, want) {
			t.Errorf("forbidden %q lacks %q", forbidden, want)
		}
	}

	dir, _, err = SignalPaths(cfg, config.GatewayChannelConfig{Type: "signal", SignalDataDir: "/keys/signal"})
	if err != nil || dir != "/keys/signal" {
		t.Fatalf("configured dir = %q, %v", dir, err)
	}
	if _, _, err := SignalPaths(&config.Config{}, config.GatewayChannelConfig{Type: "signal"}); err == nil {
		t.Fatal("no data_dir and no signal_data_dir accepted")
	}
}

// Two signal-cli processes for one account must never overlap: the old
// holder's child is gone before the lease could expire for another node.
func TestSignalChildStopsInsideItsLease(t *testing.T) {
	t.Parallel()
	if stop := singleton.LeaseStaleAfter(signalLeaseTTL) + signalcli.StopGrace + signalClockSkew; stop >= signalLeaseTTL {
		t.Fatalf("signal-cli may run %s after the last renewal, not inside the %s lease", stop, signalLeaseTTL)
	}
}

// The channel starts only where every tool is held by Landlock and
// signal-cli gets its own namespaces: on any other host, or with a shell
// that would run unconfined, a tool could read the keys or write to
// signal-cli's input.
func TestSignalChannelNeedsEveryToolConfined(t *testing.T) {
	t.Parallel()
	full := sandbox.CapabilityReport{OS: "linux", LandlockSupported: true, UserNamespacesSupported: true, NetNamespacesSupported: true}
	if err := signalToolsConfined(full, false); err != nil {
		t.Fatalf("refused a fully confined host: %v", err)
	}
	noLandlock, noUserNS, noNetNS := full, full, full
	noLandlock.LandlockSupported = false
	noUserNS.UserNamespacesSupported = false
	noNetNS.NetNamespacesSupported = false
	for name, r := range map[string]sandbox.CapabilityReport{
		"not linux":   {OS: "non-linux", SandboxMode: "none"},
		"no landlock": noLandlock,
		"no userns":   noUserNS,
		"no netns":    noNetNS,
	} {
		if err := signalToolsConfined(r, false); err == nil {
			t.Errorf("%s: channel allowed", name)
		}
	}
	if err := signalToolsConfined(full, true); err == nil {
		t.Error("channel allowed beside an unconfined shell_command")
	}
}

func TestShellWithAnOperatorPolicyIsConfined(t *testing.T) {
	t.Parallel()
	reg := tools.NewRegistry()
	n := &Node{toolRegistry: reg}
	if n.shellUnconfined() {
		t.Fatal("a node without shell_command reported an unconfined shell")
	}
	if err := reg.Register(&types.ToolDef{Name: "shell_command", Path: "builtin:shell_command", RiskTier: types.RiskIrreversible}); err != nil {
		t.Fatal(err)
	}
	if got, want := n.shellUnconfined(), len(tools.LandlockMounts()) == 0; got != want {
		t.Fatalf("shellUnconfined = %v with no operator policy, want %v", got, want)
	}
	reg.SetPolicy("shell_command", &sandbox.Policy{})
	if n.shellUnconfined() {
		t.Fatal("an operator policy gives shell_command Landlock, but it was reported unconfined")
	}
}

// The link command judges the shell from config, as the node would boot.
func TestShellUnconfinedByConfig(t *testing.T) {
	t.Parallel()
	if !shellUnconfinedByConfig(&config.Config{}, nil) {
		t.Error("no mounts and no policy.d: shell reported confined")
	}
	remote := &config.Config{}
	remote.Storage.Mounts = []config.StorageMountConfig{{Label: "s3", Type: "rclone"}}
	if !shellUnconfinedByConfig(remote, nil) {
		t.Error("a remote mount grants the shell nothing, but counted as confining it")
	}
	local := &config.Config{}
	local.Storage.Mounts = []config.StorageMountConfig{{Label: "work", Type: "local", Path: "/srv/work"}}
	if shellUnconfinedByConfig(local, nil) {
		t.Error("a local mount gives the shell Landlock, but it was reported unconfined")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "shell_command.toml"), []byte("[sandbox]\nno_new_privs = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if shellUnconfinedByConfig(&config.Config{}, []string{dir}) {
		t.Error("a policy.d policy for shell_command was not counted")
	}
}

// Once a Signal channel is built, every sandboxed command must get
// Landlock: a shell whose policy a policy.d reload has cleared is then
// refused rather than run without it.
func TestSignalChannelRequiresLandlockOfEveryCommand(t *testing.T) {
	t.Parallel()
	n := &Node{cfg: Config{SandboxRequire: []string{sandbox.MechSeccomp}}}
	if got := n.requiredMechanisms(); !slices.Equal(got, []string{sandbox.MechSeccomp}) {
		t.Fatalf("without Signal: %q", got)
	}
	n.signalRequiresLandlock = true
	if got := n.requiredMechanisms(); !slices.Equal(got, []string{sandbox.MechSeccomp, sandbox.MechLandlock}) {
		t.Fatalf("with Signal: %q", got)
	}
	if got := n.cfg.SandboxRequire; !slices.Equal(got, []string{sandbox.MechSeccomp}) {
		t.Fatalf("configured list changed: %q", got)
	}
}
