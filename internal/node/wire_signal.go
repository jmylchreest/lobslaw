package node

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jmylchreest/lobslaw/internal/egress"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/sandbox"
	"github.com/jmylchreest/lobslaw/internal/signalcli"
	"github.com/jmylchreest/lobslaw/internal/singleton"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/pkg/config"
)

// signalDataDirName is signal-cli's data directory under data_dir when
// the channel names none.
const signalDataDirName = "signal"

// signalLeaseTTL bounds how long a node that has stopped heartbeating
// keeps the Signal channel from every other node. Its holder gives the
// channel up a third of the way in, and signal-cli then has StopGrace to
// exit. That leaves a heartbeat interval of slack for a give-up that
// lands late, and signalClockSkew, before another node may start it.
const signalLeaseTTL = 30 * time.Second

// signalClockSkew is the clock difference between nodes the lease
// tolerates: each node judges the lease's expiry by its own clock.
const signalClockSkew = 5 * time.Second

// signalLeaseName is the channel's lease, kept apart from conversation
// leases in the same bucket, whose keys hold a colon. One Signal channel
// is supported, so the name is fixed: it never carries the bot's number
// into logs or the replicated lease table.
const signalLeaseName = "singleton/signal"

// signalChannel is the supervised signal-cli behind a signal channel.
type signalChannel struct {
	// hold runs the supervisor while this node owns the channel, and
	// returns once signal-cli has been stopped and reaped and the lease,
	// if any, released.
	hold func(context.Context) error
	// unprotect takes the data directory off the hardline floor and
	// releases the channel's sandbox protection.
	unprotect func()

	// stop and done are set by startSignal.
	stop context.CancelFunc
	done chan struct{}
}

// buildSignalChannel prepares signal-cli's supervision for ch, with
// serve receiving from each child once it is healthy. Until then, and
// whenever no child runs, messages wait on Signal's server.
func (n *Node) buildSignalChannel(ch config.GatewayChannelConfig, serve func(context.Context, *signalcli.Client) error) (*signalChannel, error) {
	probe := sandbox.Probe()
	n.signalRequiresLandlock = true
	if err := n.applySandboxRequire(probe); err != nil {
		return nil, err
	}
	// The host half of the check fails boot; the tool half needs the
	// tools wired, so it runs before every start of signal-cli.
	if err := signalToolsConfined(probe, false); err != nil {
		return nil, err
	}
	dataDir, err := signalDataDir(ch.SignalDataDir, n.cfg.DataDir)
	if err != nil {
		return nil, err
	}
	forbidden := toolReachablePaths(n.incomingDir(), n.cfg.Storage.Mounts, n.cfg.DataDir)
	if dataDir, err = signalcli.PrepareDataDir(dataDir, forbidden); err != nil {
		return nil, err
	}
	install, err := signalcli.ResolveInstall(ch.SignalCLI)
	if err != nil {
		return nil, err
	}
	protection, err := signalcli.Protect(install, dataDir)
	if err != nil {
		return nil, err
	}
	unprotect, err := policy.ProtectDir("signal-keys", "this is signal-cli's data directory, which holds the Signal channel's identity keys", dataDir)
	if err != nil {
		protection.Release()
		return nil, err
	}
	release := func() {
		unprotect()
		protection.Release()
	}
	spawn, err := signalcli.ExecSpawner(signalcli.SpawnConfig{
		Install:    install,
		DataDir:    dataDir,
		ProxyURL:   n.signalProxyURL(),
		Protection: protection,
		Log:        n.log,
	})
	if err != nil {
		release()
		return nil, err
	}
	sup, err := signalcli.NewSupervisor(signalcli.SupervisorConfig{
		DataDir:           dataDir,
		Account:           ch.Account,
		Forbidden:         forbidden,
		Preflight:         n.signalPreflight,
		Spawn:             spawn,
		Serve:             serve,
		MaxRestartBackoff: ch.RestartMaxBackoff,
		Log:               n.log.With("channel", "signal"),
	})
	if err != nil {
		release()
		return nil, err
	}
	sc := &signalChannel{unprotect: release}
	if n.raft == nil || n.store == nil {
		// One node, no cluster: nothing to coordinate with.
		sc.hold = func(ctx context.Context) error {
			return singleton.Run(ctx, ownedGate{}, signalLeaseName, n.log, sup.Run)
		}
		return sc, nil
	}
	lg := singleton.NewLeaseGate(signalLeaseName, signalLessor{memory.NewLeaseService(n.raft, n.store, memory.LeaseConfig{
		NodeID: n.cfg.NodeID,
		TTL:    signalLeaseTTL,
		Logger: n.log,
	})}, signalLeaseTTL, n.log)
	sc.hold = func(ctx context.Context) error { return lg.Hold(ctx, n.log, sup.Run) }
	return sc, nil
}

// startSignal runs signal-cli for as long as this node holds the
// channel's lease. A supervisor that stops for a reason restarting
// cannot fix, such as an unsafe data directory, leaves the channel down
// and the rest of the node running.
func (n *Node) startSignal(ctx context.Context) {
	sc := n.signal
	if sc == nil {
		return
	}
	ctx, sc.stop = context.WithCancel(ctx)
	sc.done = make(chan struct{})
	go func() {
		defer close(sc.done)
		// Returning releases the lease too, so a node that cannot run
		// the channel does not keep it from one that can.
		err := sc.hold(ctx)
		if err != nil && ctx.Err() == nil {
			n.log.Error("signal channel stopped", "err", err)
		}
	}()
}

// stopSignal stops signal-cli and waits for the lease to be released,
// before shutdown takes raft away. A child that will not stop in time
// keeps the lease, which then lapses rather than being cleared under it.
func (n *Node) stopSignal() {
	sc := n.signal
	if sc == nil || sc.stop == nil {
		return
	}
	sc.stop()
	select {
	case <-sc.done:
	case <-time.After(signalStopWait):
		n.log.Warn("signal-cli did not stop in time; its lease will lapse", "waited", signalStopWait)
	}
}

// signalStopWait bounds how long shutdown waits for signal-cli to stop:
// its grace, plus time to reap it and release the lease.
const signalStopWait = signalcli.StopGrace + 5*time.Second

// signalPreflight runs before every start of signal-cli and after every
// health probe. Beside the host and the shell having Landlock, the
// shell's policy, an operator's policy.d policy among them, must be one
// the sandbox's protections allow: Apply would refuse every command
// otherwise, and the operator should hear why from the channel.
func (n *Node) signalPreflight() error {
	if err := signalToolsConfined(sandbox.Probe(), n.shellUnconfined()); err != nil {
		return err
	}
	if n.toolRegistry == nil {
		return nil
	}
	if _, ok := n.toolRegistry.Get("shell_command"); !ok {
		return nil
	}
	return shellAllowed(n.toolRegistry.PolicyFor("shell_command"))
}

// shellUnconfined reports whether this node's shell_command, if it has
// one, would run with no Landlock at all.
func (n *Node) shellUnconfined() bool {
	if n.toolRegistry == nil {
		return false
	}
	if _, ok := n.toolRegistry.Get("shell_command"); !ok {
		return false
	}
	return tools.ShellUnconfined(n.toolRegistry.PolicyFor("shell_command"))
}

// shellAllowed refuses a shell whose policy under operator grants what a
// registered protection forbids.
func shellAllowed(operator *sandbox.Policy) error {
	p, err := tools.ShellPolicy(operator)
	if err != nil {
		return fmt.Errorf("signal: shell_command's policy: %w", err)
	}
	if err := sandbox.CheckProtected(p); err != nil {
		return fmt.Errorf("signal: shell_command, policy.d included: %w", err)
	}
	return nil
}

// SignalLinkPreflight is the node's confinement check for `lobslaw signal
// link`, judged from config: the host, whether shell_command would run
// without Landlock on a node booted from cfg with policyDirs, and whether
// its policy grants what the channel's protection forbids. Call it with
// the protection registered.
func SignalLinkPreflight(cfg *config.Config, policyDirs []string) error {
	shell, unconfined, err := shellPolicyByConfig(cfg, policyDirs)
	if err != nil {
		return err
	}
	if err := signalToolsConfined(sandbox.Probe(), unconfined); err != nil {
		return err
	}
	if shell == nil {
		// Its system paths still count; config's storage mounts are
		// checked with the rest of the tool grants.
		shell = &sandbox.Policy{}
	}
	return shellAllowed(shell)
}

// shellPolicyByConfig mirrors shellUnconfined without a running node: it
// returns the policy.d policy for shell_command, if any, and whether the
// shell would get no Landlock: no local storage mount and no such policy.
// A policy.d that fails to load counts as none; one refused for granting
// a protected path is returned as that error.
func shellPolicyByConfig(cfg *config.Config, policyDirs []string) (*sandbox.Policy, bool, error) {
	var policy *sandbox.Policy
	if len(policyDirs) > 0 {
		if res, err := sandbox.LoadPolicyDirs(policyDirs, sandbox.LoadOptions{}); err == nil {
			for _, err := range res.Errors {
				if errors.Is(err, sandbox.ErrProtected) {
					return nil, false, fmt.Errorf("signal: policy.d: %w", err)
				}
			}
			policy = res.Policies["shell_command"]
		}
	}
	if policy != nil {
		return policy, false, nil
	}
	for _, m := range cfg.Storage.Mounts {
		if m.Label != "" && m.Type == "local" && m.Path != "" {
			return nil, false, nil
		}
	}
	return nil, true, nil
}

// signalToolsConfined is why a tool on this node could reach signal-cli's
// keys or its input, or nil. Both are out of a tool's reach only through
// Landlock: its grants keep the data directory away, and its ptrace
// scope keeps /proc/<pid>/fd shut for a process outside the tool's
// domain. A tool without it has the node's uid and nothing else in its
// way, so the channel does not start, on any host, until every tool has
// it. signal-cli needs its own namespaces as well.
func signalToolsConfined(r sandbox.CapabilityReport, shellUnconfined bool) error {
	var missing []string
	if !r.LandlockSupported {
		missing = append(missing, sandbox.MechLandlock)
	}
	if !r.UserNamespacesSupported {
		missing = append(missing, sandbox.MechUserNS)
	}
	if !r.NetNamespacesSupported {
		missing = append(missing, sandbox.MechNetNS)
	}
	if len(missing) > 0 {
		return fmt.Errorf("signal: this host (%s %s) lacks %s; without them a tool could read signal-cli's identity keys or write to its input, so the Signal channel needs Linux with all three",
			r.OS, r.KernelVersion, strings.Join(missing, ", "))
	}
	if shellUnconfined {
		return errors.New("signal: shell_command runs without Landlock on this node, which has no storage mounts and no policy.d policy for it, so a shell command could read signal-cli's identity keys; configure either before the Signal channel can start")
	}
	return nil
}

// signalProxyURL is the egress socket URL for signal-cli's role, or ""
// when the node has no egress socket.
func (n *Node) signalProxyURL() string {
	if n.egressProvider == nil {
		return ""
	}
	return n.egressProvider.SubprocessUDSProxyURL(egress.SignalRole)
}

// toolReachablePaths are the places a tool may be granted, which the
// Signal data directory must stay out of: the storage mounts, the
// incoming directory, the MCP servers' caches and the shared temporary
// directories.
func toolReachablePaths(incomingDir string, mounts []config.StorageMountConfig, dataDir string) []string {
	paths := []string{incomingDir, "/tmp", os.TempDir(), "/dev/shm"}
	for _, m := range mounts {
		paths = append(paths, m.Path)
	}
	if cache, err := mcpCacheRoot(dataDir); err == nil {
		paths = append(paths, cache)
	}
	return paths
}

// SignalPaths resolves a signal channel's data directory and the paths
// it must stay outside, as the node does, for `lobslaw signal link`.
func SignalPaths(cfg *config.Config, ch config.GatewayChannelConfig) (string, []string, error) {
	dir, err := signalDataDir(ch.SignalDataDir, cfg.Cluster.DataDir)
	if err != nil {
		return "", nil, err
	}
	incoming := cfg.Gateway.IncomingDir
	if incoming == "" {
		incoming = tools.DefaultIncomingDir
	}
	return dir, toolReachablePaths(incoming, cfg.Storage.Mounts, cfg.Cluster.DataDir), nil
}

// signalDataDir is the channel's data directory, absolute.
func signalDataDir(configured, dataDir string) (string, error) {
	if configured == "" {
		if dataDir == "" {
			return "", errors.New("signal: set signal_data_dir, or data_dir for its default")
		}
		return absDataSubdir(dataDir, signalDataDirName)
	}
	abs, err := filepath.Abs(configured)
	if err != nil {
		return "", fmt.Errorf("signal_data_dir %q: %w", configured, err)
	}
	return abs, nil
}

// signalLessor adapts memory.LeaseService to singleton.Lessor.
type signalLessor struct{ inner *memory.LeaseService }

func (l signalLessor) Acquire(ctx context.Context, key string) (singleton.Lease, error) {
	lease, err := l.inner.Acquire(ctx, key, "")
	if err != nil {
		return nil, err
	}
	if lease == nil {
		return nil, nil
	}
	return signalLease{lease}, nil
}

type signalLease struct{ inner *memory.SessionLease }

func (l signalLease) Heartbeat(ctx context.Context) error {
	err := l.inner.Heartbeat(ctx)
	if errors.Is(err, memory.ErrLeaseLost) {
		return fmt.Errorf("%w: %w", singleton.ErrLeaseLost, err)
	}
	return err
}

func (l signalLease) Release(ctx context.Context) { l.inner.Release(ctx) }

// ownedGate always owns its singleton: a node with no raft has no peer.
type ownedGate struct{}

func (ownedGate) Owned(string) bool { return true }

func (ownedGate) Watch(string) <-chan bool {
	ch := make(chan bool, 1)
	ch <- true
	return ch
}

func (ownedGate) Unwatch(string, <-chan bool) {}
