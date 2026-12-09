package node

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
	"github.com/jmylchreest/lobslaw/internal/signalcli"
	"github.com/jmylchreest/lobslaw/internal/singleton"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/internal/turn"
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
// The budget holds even if the give-up lands a whole heartbeat late, as
// it could on a host too loaded to run its timer on time.
func TestSignalChildStopsInsideItsLease(t *testing.T) {
	t.Parallel()
	stop := singleton.LeaseStaleAfter(signalLeaseTTL) + singleton.LeaseHeartbeatEvery(signalLeaseTTL) +
		signalcli.StopGrace + signalClockSkew
	if stop > signalLeaseTTL {
		t.Fatalf("signal-cli may run %s after the last renewal started, past the %s lease", stop, signalLeaseTTL)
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
func TestShellPolicyByConfig(t *testing.T) {
	t.Parallel()
	if _, unconfined, _ := shellPolicyByConfig(&config.Config{}, nil); !unconfined {
		t.Error("no mounts and no policy.d: shell reported confined")
	}
	remote := &config.Config{}
	remote.Storage.Mounts = []config.StorageMountConfig{{Label: "s3", Type: "rclone"}}
	if _, unconfined, _ := shellPolicyByConfig(remote, nil); !unconfined {
		t.Error("a remote mount grants the shell nothing, but counted as confining it")
	}
	local := &config.Config{}
	local.Storage.Mounts = []config.StorageMountConfig{{Label: "work", Type: "local", Path: "/srv/work"}}
	if _, unconfined, _ := shellPolicyByConfig(local, nil); unconfined {
		t.Error("a local mount gives the shell Landlock, but it was reported unconfined")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "shell_command.toml"), []byte("[sandbox]\nno_new_privs = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if p, unconfined, _ := shellPolicyByConfig(&config.Config{}, []string{dir}); unconfined || p == nil {
		t.Error("a policy.d policy for shell_command was not counted")
	}
}

// An operator's shell policy is what gives a node without storage mounts
// its Landlock. One granting what the channel's protection forbids is
// refused by the preflight, which names it, as well as by every Apply.
func TestShellAllowedChecksTheChannelsProtection(t *testing.T) { // not parallel: protections are process-wide
	dataDir := filepath.Join(outsideShellGrants(t), "signal")
	if err := os.Mkdir(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := shellAllowed(&sandbox.Policy{Mounts: []sandbox.PolicyMount{{Path: filepath.Dir(dataDir), Read: true}}}); err != nil {
		t.Fatalf("refused with nothing protected: %v", err)
	}
	prot, err := sandbox.Protect("the Signal channel", []string{dataDir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer prot.Release()
	if err := shellAllowed(&sandbox.Policy{Mounts: []sandbox.PolicyMount{{Path: filepath.Dir(dataDir), Read: true}}}); !errors.Is(err, sandbox.ErrProtected) {
		t.Fatalf("a shell policy over the data directory: err = %v, want it refused", err)
	}
	if err := shellAllowed(&sandbox.Policy{}); err != nil {
		t.Fatalf("the shell's own floor refused: %v", err)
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

// The preflight the supervisor runs checks the live shell policy, so a
// policy.d reload that grants the data directory stops signal-cli.
func TestSignalPreflightRefusesAShellPolicyOverTheDataDir(t *testing.T) { // not parallel: protections are process-wide
	if signalToolsConfined(sandbox.Probe(), false) != nil {
		t.Skip("this host cannot run the Signal channel at all")
	}
	reg := tools.NewRegistry()
	if err := reg.Register(&types.ToolDef{Name: "shell_command", Path: "builtin:shell_command", RiskTier: types.RiskIrreversible}); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(outsideShellGrants(t), "signal")
	if err := os.Mkdir(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	prot, err := sandbox.Protect("the Signal channel", []string{dataDir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer prot.Release()
	n := &Node{toolRegistry: reg}
	reg.SetPolicy("shell_command", &sandbox.Policy{})
	if err := n.signalPreflight(); err != nil {
		t.Fatalf("refused a shell policy clear of the data directory: %v", err)
	}
	reg.SetPolicy("shell_command", &sandbox.Policy{Mounts: []sandbox.PolicyMount{{Path: filepath.Dir(dataDir), Read: true}}})
	if err := n.signalPreflight(); !errors.Is(err, sandbox.ErrProtected) {
		t.Fatalf("a shell policy granting the data directory's parent: err = %v", err)
	}
}

// outsideShellGrants is a resolved temporary directory the shell's own
// system paths do not cover, as /tmp is.
func outsideShellGrants(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/var/tmp", "signal-")
	if err != nil {
		t.Skipf("no directory outside the shell's grants: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

// Senders are keyed by ACI (decision D3), so a number in user_scopes
// stops boot rather than locking its person out without a word.
func TestSignalHandlerRefusesANumberInUserScopes(t *testing.T) {
	t.Parallel()
	n := &Node{log: slog.New(slog.DiscardHandler)}
	var runner signalTestRunner
	if _, err := n.buildSignalHandler(config.GatewayChannelConfig{
		Type: "signal", UserScopes: map[string]string{"+447700900999": "owner"},
	}, runner); err == nil {
		t.Fatal("a phone number was accepted as a user_scopes key")
	}
	if _, err := n.buildSignalHandler(config.GatewayChannelConfig{
		Type: "signal", UserScopes: map[string]string{"6d3c1a2b-0f4e-4c5d-9a8b-7c6d5e4f3a2b": "owner"},
	}, runner); err != nil {
		t.Fatal(err)
	}
}

type signalTestRunner struct{}

func (signalTestRunner) Run(context.Context, turn.Request) (*turn.Response, error) {
	return &turn.Response{}, nil
}

func (signalTestRunner) Resume(context.Context, turn.Request, []turn.Message) (*turn.Response, error) {
	return &turn.Response{}, nil
}

// #578: an unpaired sender gets nothing. Signal does not take the
// gateway-wide unknown_user_scope, however permissive it is: only a
// sender listed in the channel's user_scopes runs a turn.
func TestSignalIgnoresTheGatewaysUnknownUserScope(t *testing.T) {
	t.Parallel()
	const (
		account = "+447700900123"
		known   = "6d3c1a2b-0f4e-4c5d-9a8b-7c6d5e4f3a2b"
		unknown = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	)
	n := &Node{log: slog.New(slog.DiscardHandler)}
	n.cfg.Gateway.UnknownUserScope = "public"
	runner := &countingSignalRunner{}
	h, err := n.buildSignalHandler(config.GatewayChannelConfig{
		Type: "signal", UserScopes: map[string]string{known: "owner"},
	}, runner)
	if err != nil {
		t.Fatal(err)
	}

	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	var (
		mu      sync.Mutex
		methods []string
	)
	go func() {
		defer func() { _ = stdoutW.Close() }()
		sc := bufio.NewScanner(stdinR)
		for sc.Scan() {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			_ = json.Unmarshal(sc.Bytes(), &req)
			mu.Lock()
			methods = append(methods, req.Method)
			mu.Unlock()
			result := `{"results":[{"type":"SUCCESS"}]}`
			if req.Method == "subscribeReceive" {
				result = `0`
			}
			_, _ = io.WriteString(stdoutW, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":`+result+"}\n")
			if req.Method == "subscribeReceive" {
				for _, sender := range []string{unknown, known} {
					_, _ = io.WriteString(stdoutW, `{"jsonrpc":"2.0","method":"receive","params":{"subscription":0,"result":{"account":"`+account+
						`","envelope":{"sourceUuid":"`+sender+`","timestamp":1765200000000,"dataMessage":{"timestamp":1765200000000,"message":"hi"}}}}}`+"\n")
				}
			}
		}
	}()
	c := signalcli.NewClient(stdoutR, stdinW, account, n.log)
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- h.Serve(ctx, c) }()
	defer func() {
		cancel()
		<-served
		c.Abandon()
		_ = stdinW.Close()
		<-c.Done()
	}()

	deadline := time.Now().Add(5 * time.Second)
	for runner.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if got := runner.senders(); !slices.Equal(got, []string{known}) {
		t.Fatalf("turns ran for %q; only the listed sender should get one", got)
	}
}

// countingSignalRunner records whose turns ran.
type countingSignalRunner struct {
	mu   sync.Mutex
	from []string
}

func (r *countingSignalRunner) Run(_ context.Context, req turn.Request) (*turn.Response, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.from = append(r.from, req.ChannelID)
	return &turn.Response{Reply: "ok"}, nil
}

func (r *countingSignalRunner) Resume(context.Context, turn.Request, []turn.Message) (*turn.Response, error) {
	return &turn.Response{}, nil
}

func (r *countingSignalRunner) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.from)
}

func (r *countingSignalRunner) senders() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.from)
}
