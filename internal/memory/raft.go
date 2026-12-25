package memory

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/raft"
	raftboltdb "github.com/hashicorp/raft-boltdb/v2"

	"github.com/jmylchreest/lobslaw/internal/dataformat"
)

const (
	// RaftLogFile is the bolt-backed log raft keeps directly under
	// DataDir.
	RaftLogFile = "raft.db"
	// SnapshotDir is the directory lobslaw hands to
	// raft.NewFileSnapshotStore, directly under DataDir.
	SnapshotDir = "snapshots"
	// snapshotMetaFile is the marker hashicorp's file snapshot store
	// writes into each completed snapshot directory. A directory still
	// being installed sits beside it as <id>.tmp and carries no
	// completed snapshot.
	snapshotMetaFile = "meta.json"
	// librarySnapshotDir is hashicorp's own "snapshots" component, nested
	// beneath the base NewRaft hands NewFileSnapshotStore.
	librarySnapshotDir = "snapshots"
)

// RaftSnapshotPresent reports whether dataDir holds at least one
// completed raft snapshot. The store's base is <dataDir>/snapshots, but
// hashicorp's file snapshot store nests its own "snapshots" folder below
// that base, so completed snapshots sit at
// <dataDir>/snapshots/snapshots/<id>/ with their meta.json marker inside.
// A *.tmp directory is an install still in progress and does not count;
// neither does a node that has never snapshotted, whose missing outer or
// inner directory is not an error. Other read failures — including a
// path that exists but is not a directory — are returned rather than
// read as "none", so callers fail closed instead of writing into a state
// a snapshot would replace at the next start.
//
// Deliberately does not use raft.NewFileSnapshotStore: that creates the
// directory as a side effect, and every caller here is a read-only
// check that must not disturb the node's data directory.
func RaftSnapshotPresent(dataDir string) (bool, error) {
	snapDir := filepath.Join(dataDir, SnapshotDir, librarySnapshotDir)
	entries, err := os.ReadDir(snapDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("read %s: %w", snapDir, err)
	}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasSuffix(entry.Name(), ".tmp") {
			continue
		}
		metaPath := filepath.Join(snapDir, entry.Name(), snapshotMetaFile)
		if _, statErr := os.Stat(metaPath); statErr != nil {
			if !errors.Is(statErr, os.ErrNotExist) {
				return false, fmt.Errorf("stat %s: %w", metaPath, statErr)
			}
			continue
		}
		return true, nil
	}
	return false, nil
}

// RaftConfig holds the parameters for constructing a Raft node.
type RaftConfig struct {
	// NodeID is the raft.ServerID — must be stable across restarts.
	NodeID string
	// LocalAddr is this node's gRPC listen address as peers see it.
	// For the in-memory transport, pass a label matching NodeID.
	LocalAddr raft.ServerAddress
	// DataDir is where raft.db + snapshots/ live.
	DataDir string
	// Bootstrap, when true AND no prior raft state exists on disk,
	// makes NewRaft form a fresh single-voter cluster from this
	// node. With existing state present, this flag is ignored — the
	// persisted configuration wins. The orchestration layer
	// (internal/node) decides whether to set this based on the join
	// flow's outcome; tests pass true to skip the join dance.
	Bootstrap bool
	// Transport is the raft.Transport implementation. The node
	// injects pkg/rafttransport's gRPC transport; tests can pass
	// raft.NewInmemTransport(...) for single-process verification.
	Transport raft.Transport
	// Timeouts override Raft's heartbeat/election tuning. Zero values
	// use sensible defaults tuned for test stability.
	HeartbeatTimeout   time.Duration
	ElectionTimeout    time.Duration
	LeaderLeaseTimeout time.Duration
	CommitTimeout      time.Duration
	// Logger receives raft's structured chatter (via an hclog adapter)
	// and the leadership-change watcher's INFO logs. Nil → slog.Default.
	Logger *slog.Logger
}

// RaftNode wraps a *raft.Raft with its dependencies. Callers do not
// operate on the inner fields directly — use the Apply/Shutdown
// methods.
type RaftNode struct {
	control         chan struct{}
	leadership      leadershipFence
	upgradeProbe    func(context.Context, raft.Server) (*UpgradePeer, error)
	automaticReady  func() bool
	memberReadiness memberReadiness
	// controlBarrier replaces Raft.Barrier in control reads. Tests only.
	controlBarrier func(time.Duration) raft.Future

	Raft      *raft.Raft
	transport raft.Transport
	logStore  *raftboltdb.BoltStore
	snapStore raft.SnapshotStore
	fsm       *FSM
	dataDir   string
	log       *slog.Logger
	stopWatch chan struct{}
	watchOnce sync.Once
	// stopOnce makes Shutdown idempotent. watchOnce guards starting
	// the state-watcher; this guards stopping it.
	stopOnce sync.Once
	watchWG  sync.WaitGroup

	// fwd holds the leader-forwarding connection cache. Always
	// non-nil; its dialer stays nil until internal/node wires one,
	// and a nil dialer is what makes ApplyOrForward fail loudly on a
	// follower rather than appear to succeed. See leaderfwd.go.
	fwd *leaderConns

	// nodeID, localAddr are kept so BootstrapSelf can install a
	// single-voter config without re-threading the values.
	nodeID    raft.ServerID
	localAddr raft.ServerAddress
	// hadState records the result of raft.HasExistingState as seen
	// at NewRaft time — used by the boot orchestration to choose
	// between resume / join / bootstrap.
	hadState bool

	// onLeadership is invoked from the state-watcher goroutine
	// whenever raft leadership flips on this node. internal/node
	// wires this to a singleton.LeaderGate so leader-gated workloads
	// (e.g. the telegram long-poller) start/stop correctly. nil-safe.
	//
	// Guarded by onLeadershipMu: the watcher goroutine is already
	// running by the time boot registers the callback, so the write
	// in SetLeadershipCallback races the read in publishLeadership.
	onLeadershipMu sync.RWMutex
	onLeadership   func(bool)
}

// NewRaft constructs a Raft node bound to fsm. The transport comes
// from cfg, so this stays agnostic to whether it is talking over gRPC
// or to peers in the same process.
func NewRaft(cfg RaftConfig, fsm *FSM) (*RaftNode, error) {
	if cfg.NodeID == "" {
		return nil, fmt.Errorf("RaftConfig: NodeID required")
	}
	if cfg.DataDir == "" {
		return nil, fmt.Errorf("RaftConfig: DataDir required")
	}
	if cfg.Transport == nil {
		return nil, fmt.Errorf("RaftConfig: Transport required")
	}
	if cfg.LocalAddr == "" {
		return nil, fmt.Errorf("RaftConfig: LocalAddr required")
	}
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}

	raftDB := filepath.Join(cfg.DataDir, RaftLogFile)
	boltStore, err := raftboltdb.New(raftboltdb.Options{Path: raftDB})
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", RaftLogFile, err)
	}

	snapDir := filepath.Join(cfg.DataDir, SnapshotDir)
	snapStore, err := raft.NewFileSnapshotStore(snapDir, retainedSnapshots, os.Stderr)
	if err != nil {
		_ = boltStore.Close()
		return nil, fmt.Errorf("create snapshot store: %w", err)
	}

	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	raftCfg := raft.DefaultConfig()
	raftCfg.LocalID = raft.ServerID(cfg.NodeID)
	// The synchronous leadership fence requires unbuffered command admission.
	raftCfg.BatchApplyCh = false
	raftCfg.Logger = newHCLogAdapter(logger, "raft")
	raftCfg.HeartbeatTimeout = nonZeroDur(cfg.HeartbeatTimeout, DefaultRaftHeartbeatTimeout)
	raftCfg.ElectionTimeout = nonZeroDur(cfg.ElectionTimeout, DefaultRaftElectionTimeout)
	raftCfg.LeaderLeaseTimeout = nonZeroDur(cfg.LeaderLeaseTimeout, DefaultRaftLeaderLeaseTimeout)
	raftCfg.CommitTimeout = nonZeroDur(cfg.CommitTimeout, DefaultRaftCommitTimeout)

	hadState, err := raft.HasExistingState(boltStore, boltStore, snapStore)
	if err != nil {
		_ = boltStore.Close()
		return nil, fmt.Errorf("check raft state: %w", err)
	}

	manifest, err := dataformat.ReadManifest(cfg.DataDir)
	if err != nil {
		_ = boltStore.Close()
		return nil, err
	}
	_, covered, err := inspectSnapshots(context.Background(), cfg.DataDir, fsm.store.key)
	if err != nil {
		_ = boltStore.Close()
		return nil, fmt.Errorf("snapshot compatibility preflight: %w", err)
	}
	logs, err := preflightLogs(context.Background(), boltStore, manifest.LegacyFormat, covered)
	if err != nil {
		_ = boltStore.Close()
		return nil, fmt.Errorf("data compatibility preflight: %w", err)
	}
	r, err := raft.NewRaft(raftCfg, fsm, logs, boltStore, snapStore, cfg.Transport)
	if err != nil {
		_ = boltStore.Close()
		return nil, fmt.Errorf("construct raft: %w", err)
	}

	// Bootstrap is honoured only on a virgin data dir. If state exists,
	// the persisted configuration wins — re-bootstrapping would either
	// be a no-op (raft.ErrCantBootstrap) or, worse, break a working
	// multi-node cluster by trying to install a single-voter config.
	if cfg.Bootstrap && !hadState {
		future := r.BootstrapCluster(raft.Configuration{
			Servers: []raft.Server{
				{ID: raft.ServerID(cfg.NodeID), Address: cfg.LocalAddr, Suffrage: raft.Voter},
			},
		})
		if err := future.Error(); err != nil && !errors.Is(err, raft.ErrCantBootstrap) {
			_ = r.Shutdown().Error()
			_ = boltStore.Close()
			return nil, fmt.Errorf("bootstrap cluster: %w", err)
		}
	}

	node := &RaftNode{
		control:   make(chan struct{}, 1),
		Raft:      r,
		transport: cfg.Transport,
		logStore:  boltStore,
		snapStore: snapStore,
		fsm:       fsm,
		dataDir:   cfg.DataDir,
		log:       logger,
		stopWatch: make(chan struct{}),
		nodeID:    raft.ServerID(cfg.NodeID),
		localAddr: cfg.LocalAddr,
		hadState:  hadState,
		fwd:       &leaderConns{},
	}
	node.installControlFence()
	node.startStateWatch()
	return node, nil
}

// HadStateOnBoot reports whether NewRaft loaded a non-empty raft.db
// at construction time. The orchestration layer uses this to
// distinguish "virgin node — try to join then bootstrap" from
// "existing node — resume and verify membership".
func (n *RaftNode) HadStateOnBoot() bool { return n.hadState }

// IsInConfiguration reports whether this node's LocalID appears in the latest configuration.
func (n *RaftNode) IsInConfiguration() bool {
	cfgFuture := n.Raft.GetConfiguration()
	if err := cfgFuture.Error(); err != nil {
		return false
	}
	for _, s := range cfgFuture.Configuration().Servers {
		if s.ID == n.nodeID {
			return true
		}
	}
	return false
}

// CommittedSelfAddress reports the latest address and whether its configuration is committed.
func (n *RaftNode) CommittedSelfAddress() (raft.ServerAddress, bool) {
	return committedSelfAddress(n.selfAddress, n.Raft.CommitIndex, n.configurationAbove)
}

// maxPendingScan bounds the log tail read when checking for an uncommitted configuration.
const maxPendingScan = 1024

// committedSelfAddress reads the address either side of the pending check, so a rollback during the check is not certified.
func committedSelfAddress(self func() raft.ServerAddress, commitIndex func() uint64, pending func(commit uint64) bool) (raft.ServerAddress, bool) {
	addr := self()
	commit := commitIndex()
	if addr == "" || commit == 0 || pending(commit) {
		return addr, false
	}
	return addr, self() == addr
}

func (n *RaftNode) selfAddress() raft.ServerAddress {
	for _, s := range n.ConfigurationServers() {
		if s.ID == n.nodeID {
			return s.Address
		}
	}
	return ""
}

// configurationAbove reports whether a configuration entry may sit above commit; unreadable or oversized tails count as pending.
func (n *RaftNode) configurationAbove(commit uint64) bool {
	last, err := n.logStore.LastIndex()
	if err != nil || last-min(last, commit) > maxPendingScan {
		return true
	}
	for index := commit + 1; index <= last; index++ {
		var entry raft.Log
		if err := n.logStore.GetLog(index, &entry); err != nil || entry.Type == raft.LogConfiguration {
			return true
		}
	}
	return false
}

// ConfigurationServers returns the latest Raft configuration, which may be uncommitted.
func (n *RaftNode) ConfigurationServers() []raft.Server {
	cfgFuture := n.Raft.GetConfiguration()
	if err := cfgFuture.Error(); err != nil {
		return nil
	}
	return cfgFuture.Configuration().Servers
}

// BootstrapSelf installs a single-voter configuration containing
// only this node. Safe to call on a node that already has state —
// raft returns ErrCantBootstrap which we swallow. Used by the boot
// orchestration when no existing cluster could be reached.
func (n *RaftNode) BootstrapSelf() error {
	future := n.Raft.BootstrapCluster(raft.Configuration{
		Servers: []raft.Server{
			{ID: n.nodeID, Address: n.localAddr, Suffrage: raft.Voter},
		},
	})
	if err := future.Error(); err != nil && !errors.Is(err, raft.ErrCantBootstrap) {
		return fmt.Errorf("bootstrap cluster: %w", err)
	}
	return nil
}

// WaitForConfigInclusion blocks until this node's LocalID appears in
// the committed configuration (i.e. the cluster leader has processed
// our AddVoter and replicated the new config to us), or until ctx is
// cancelled. Used after the join flow to confirm the leader actually
// added us before declaring boot success.
func (n *RaftNode) WaitForConfigInclusion(ctx context.Context, poll time.Duration) error {
	if poll <= 0 {
		poll = leaderPollInterval
	}
	t := time.NewTicker(poll)
	defer t.Stop()
	for {
		if n.IsInConfiguration() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

// startStateWatch spawns a goroutine that emits INFO logs whenever
// raft leadership flips or the cluster configuration changes. This
// is the bit operators actually want to see at a glance — raft's own
// logger covers the rest at debug.
//
// Leadership transitions reach the onLeadership callback through
// THREE paths, and any of them is sufficient on its own:
//
//  1. raft.LeaderCh() — primary signal, but a buffered size-1 chan;
//     rapid Leader→Follower→Leader bounces can drop a transition.
//  2. RaftState observer events — every internal state change.
//  3. A 1s reconciliation tick that re-publishes the current state.
//
// publishLeadership() is idempotent (LeaderGate.Publish no-ops when
// the value matches), so over-firing is cheap and double-publishing
// from different paths is harmless. The reconciliation tick is the
// safety net for cases where both observer + leaderCh miss an edge
// (e.g. demotion during raft shutdown of the previous term).
func (n *RaftNode) startStateWatch() {
	n.watchOnce.Do(func() {
		n.watchWG.Go(func() {
			leaderCh := n.Raft.LeaderCh()
			obsCh := make(chan raft.Observation, raftObservationBuffer)
			obs := raft.NewObserver(obsCh, false, func(o *raft.Observation) bool {
				switch o.Data.(type) {
				case raft.LeaderObservation, raft.PeerObservation, raft.RaftState:
					return true
				}
				return false
			})
			n.Raft.RegisterObserver(obs)
			defer n.Raft.DeregisterObserver(obs)

			// Periodic DEBUG snapshot of cluster state.
			snapshot := time.NewTicker(stateLogInterval)
			defer snapshot.Stop()

			// Reconciliation tick — the safety net described above.
			// 1s is fast enough that singleton workloads (telegram
			// poller, scheduler claims) catch up well within a
			// human-noticeable window after any missed edge.
			reconcile := time.NewTicker(stateReconcileInterval)
			defer reconcile.Stop()

			for {
				select {
				case <-n.stopWatch:
					return
				case <-n.fsm.Failed():
					n.log.Error("stopping raft after unsupported committed entry", "err", n.fsm.Failure())
					// Never wait for shutdown from a watcher of the FSM callback.
					n.Raft.Shutdown()
					return
				case <-n.fsm.store.Failed():
					n.log.Error("stopping raft after unrecoverable snapshot restore", "err", n.fsm.store.Failure())
					// Shutdown is asynchronous: waiting here would deadlock if
					// the FSM restore is still draining an old transaction.
					n.Raft.Shutdown()
					return
				case <-snapshot.C:
					n.logClusterSnapshot()
				case <-reconcile.C:
					n.publishLeadership()
				case isLeader := <-leaderCh:
					addr, id := n.Raft.LeaderWithID()
					n.log.Info("raft leadership changed",
						"is_leader", isLeader,
						"leader_id", string(id),
						"leader_addr", string(addr),
						"term", n.Raft.CurrentTerm())
					n.publishLeadership()
				case ev := <-obsCh:
					switch d := ev.Data.(type) {
					case raft.LeaderObservation:
						n.log.Info("raft leader observed",
							"leader_id", string(d.LeaderID),
							"leader_addr", string(d.LeaderAddr),
							"term", n.Raft.CurrentTerm())
					case raft.PeerObservation:
						n.log.Info("raft peer changed",
							"peer_id", string(d.Peer.ID),
							"peer_addr", string(d.Peer.Address),
							"removed", d.Removed,
							"suffrage", d.Peer.Suffrage.String())
					case raft.RaftState:
						n.log.Info("raft state changed", "state", d.String())
					}
					// State / leader / peer change → re-publish.
					// LeaderObservation in particular flags a
					// leader-loss-with-no-immediate-replacement that
					// the buffered LeaderCh can swallow.
					n.publishLeadership()
				}
			}
		})
	})
}

// publishLeadership reconciles readiness and emits the current leadership state to the registered callback.
func (n *RaftNode) publishLeadership() {
	n.updateReadinessBarrier()
	n.onLeadershipMu.RLock()
	cb := n.onLeadership
	n.onLeadershipMu.RUnlock()
	if cb == nil {
		return
	}
	// Called outside the lock: the callback runs arbitrary
	// subscriber code (starting and stopping leader-gated workloads),
	// and holding a lock across that invites deadlock with anything
	// that calls back into this node.
	cb(n.Raft.State() == raft.Leader)
}

// logClusterSnapshot emits a single DEBUG line summarising current
// raft state — leader, term, log indexes, and the per-server
// configuration with suffrages. The configuration section is what
// usually surfaces split-brain bootstraps: each node listing only
// itself means they bootstrapped independently and never joined.
func (n *RaftNode) logClusterSnapshot() {
	if !n.log.Enabled(context.Background(), slog.LevelDebug) {
		return
	}
	stats := n.Raft.Stats()
	leaderAddr, leaderID := n.Raft.LeaderWithID()

	servers := []string{}
	cfgFuture := n.Raft.GetConfiguration()
	if err := cfgFuture.Error(); err == nil {
		for _, s := range cfgFuture.Configuration().Servers {
			servers = append(servers, fmt.Sprintf("%s@%s(%s)", s.ID, s.Address, s.Suffrage))
		}
	}

	n.log.Debug("raft cluster snapshot",
		"local_id", n.Raft.String(),
		"state", stats["state"],
		"term", stats["term"],
		"leader_id", string(leaderID),
		"leader_addr", string(leaderAddr),
		"last_log_index", stats["last_log_index"],
		"applied_index", stats["applied_index"],
		"commit_index", stats["commit_index"],
		"num_peers", stats["num_peers"],
		"last_contact", stats["last_contact"],
		"servers", servers,
	)
}

func nonZeroDur(v, fallback time.Duration) time.Duration {
	if v > 0 {
		return v
	}
	return fallback
}

// AddVoter requests that addr (a future cluster member at the given
// raft.ServerAddress) join as a voting member. Must be called on the
// leader.
func (n *RaftNode) AddVoter(id raft.ServerID, addr raft.ServerAddress) error {
	return n.AddVoterContext(context.Background(), id, addr)
}

func (n *RaftNode) AddVoterContext(ctx context.Context, id raft.ServerID, addr raft.ServerAddress) error {
	ctx, cancel := controlContext(ctx, addVoterTimeout)
	defer cancel()
	lease, before, err := n.readControl(ctx)
	if err != nil {
		return err
	}
	lease.release()
	if before.state.Prepared != nil {
		return fmt.Errorf("membership is frozen by upgrade %s", before.state.Prepared.ID)
	}
	if n.upgradeProbe != nil {
		peer, err := n.upgradeProbe(ctx, raft.Server{ID: id, Address: addr})
		if err != nil {
			return err
		}
		if peer == nil || peer.ID != string(id) {
			return errors.New("member identity mismatch")
		}
		if err := peer.supports(before.state.Required()); err != nil {
			return err
		}
	}
	lease, after, err := n.readControl(ctx)
	if err != nil {
		return err
	}
	defer lease.release()
	if !before.matches(after) {
		return errControlChanged
	}
	future, err := n.enqueueControl(ctx, before.generation, func(timeout time.Duration) raft.Future { return n.Raft.AddVoter(id, addr, 0, timeout) })
	if err != nil {
		return err
	}
	return lease.wait(ctx, future)
}

// FSM returns the finite-state machine this Raft node is driving.
// Exposed so read-path code (minimal PolicyService, tests) can access
// the backing Store without going through raft.Apply.
func (n *RaftNode) FSM() *FSM {
	return n.fsm
}

// AppliedIndex returns the highest log index that has been applied
// to the FSM. Used by the scheduler to detect "FSM still catching
// up after election" — fireDue waits for AppliedIndex to reach
// LastIndex before scanning, otherwise it reads mid-replay state
// and re-fires already-completed commitments.
func (n *RaftNode) AppliedIndex() uint64 { return n.Raft.AppliedIndex() }

// LastIndex returns the highest log index that has been COMMITTED
// to the raft log (durable, replicated to a quorum). Pair with
// AppliedIndex to determine FSM catch-up.
func (n *RaftNode) LastIndex() uint64 { return n.Raft.LastIndex() }

// Barrier is a hashicorp/raft primitive: appends a no-op log entry
// AND blocks until that entry is applied to the FSM. Used by the
// scheduler at startup to guarantee the FSM has caught up to the
// leader's view before scanning. Returns ErrLeadershipTransferInProgress
// or context errors if not the leader / cancelled. Leader-only.
func (n *RaftNode) Barrier(timeout time.Duration) error {
	return n.Raft.Barrier(timeout).Error()
}

// IsLeader reports whether this node currently holds Raft leadership.
// Non-leader writes through raft.Apply return ErrNotLeader; callers
// that want to be polite check IsLeader first and redirect.
func (n *RaftNode) IsLeader() bool {
	return n.Raft.State() == raft.Leader
}

// SetLeadershipCallback registers a function called whenever raft
// leadership flips on this node. internal/node uses this to feed a
// singleton.LeaderGate. Pass nil to clear. Replaces any previous
// callback — only one consumer is expected because the gate itself
// fans out to subscribers.
//
// On non-nil registration, the current leadership state is published
// immediately. Without that seed, a leadership transition that
// happened between NewRaft (which starts the state-watcher) and the
// caller wiring this callback would be lost — the gate would carry
// false until the next genuine flip.
func (n *RaftNode) SetLeadershipCallback(cb func(bool)) {
	n.onLeadershipMu.Lock()
	n.onLeadership = cb
	n.onLeadershipMu.Unlock()
	if cb != nil {
		cb(n.Raft.State() == raft.Leader)
	}
}

// LeaderAddress returns the current leader's advertised address. Empty
// during an election.
func (n *RaftNode) LeaderAddress() raft.ServerAddress {
	addr, _ := n.Raft.LeaderWithID()
	return addr
}

// Apply applies locally through Raft. Request paths should use ApplyOrForward.
func (n *RaftNode) Apply(data []byte, timeout time.Duration) (any, error) {
	return n.ApplyLeaderOnly(data, timeout)
}

// ApplyLeaderOnly serialises data through Raft on the leader and returns the FSM response.
func (n *RaftNode) ApplyLeaderOnly(data []byte, timeout time.Duration) (any, error) {
	return n.ApplyContext(context.Background(), data, timeout)
}

func (n *RaftNode) ApplyContext(ctx context.Context, data []byte, timeout time.Duration) (any, error) {
	return n.ApplyContextIf(ctx, data, timeout, nil)
}

// ApplyContextIf checks the caught-up store under the Raft proposal lease.
// A nil check applies unconditionally. A false check skips the write.
func (n *RaftNode) ApplyContextIf(ctx context.Context, data []byte, timeout time.Duration, check func() (bool, error)) (any, error) {
	ctx, cancel := controlContext(ctx, timeout)
	defer cancel()
	lease, view, err := n.readControl(ctx)
	if err != nil {
		return nil, err
	}
	defer lease.release()
	if check != nil {
		ok, err := check()
		if err != nil || !ok {
			return nil, err
		}
	}
	data, err = n.fsm.store.prepareWorkAudience(data)
	if err != nil {
		return nil, err
	}
	if err := n.validateProposal(data); err != nil {
		return nil, err
	}
	return n.applyControl(ctx, lease, view.generation, data)
}

func (n *RaftNode) applyControl(ctx context.Context, lease *controlLease, generation uint64, data []byte) (any, error) {
	data, err := dataformat.CurrentLog(data)
	if err != nil {
		return nil, err
	}
	var applied raft.ApplyFuture
	future, err := n.enqueueControl(ctx, generation, func(timeout time.Duration) raft.Future {
		// leader-only: this is the local submission after control-state validation.
		applied = n.Raft.Apply(data, timeout)
		return applied
	})
	if err != nil {
		return nil, err
	}
	if err := lease.wait(ctx, future); err != nil {
		return nil, err
	}
	return applied.Response(), nil
}

func (n *RaftNode) applyRaw(data []byte, timeout time.Duration) (any, error) {
	var err error
	data, err = dataformat.CurrentLog(data)
	if err != nil {
		return nil, err
	}
	// leader-only: test fixtures use this to exercise raw Raft submission.
	future := n.Raft.Apply(data, timeout)
	if err := future.Error(); err != nil {
		return nil, err
	}
	return future.Response(), nil
}

// WaitForLeader blocks until this node becomes the leader, ctx ends or timeout elapses.
// Used by single-node startup + tests.
func (n *RaftNode) WaitForLeader(ctx context.Context, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	changed := make(chan raft.Observation, 1)
	obs := raft.NewObserver(changed, false, func(o *raft.Observation) bool {
		_, ok := o.Data.(raft.RaftState)
		return ok
	})
	// Registered before the first check so a transition between the two still wakes the wait.
	n.Raft.RegisterObserver(obs)
	defer n.Raft.DeregisterObserver(obs)
	for n.Raft.State() != raft.Leader {
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for leader (state=%s): %w", n.Raft.State(), ctx.Err())
		case <-changed:
		}
	}
	return nil
}

// Shutdown closes the Raft node and its log/snapshot backing.
//
// Idempotent. Callers legitimately shut a node down more than once —
// an explicit stop followed by a deferred cleanup is the obvious
// shape, and a second call used to panic on the closed channel rather
// than doing nothing.
func (n *RaftNode) Shutdown() error {
	n.stopOnce.Do(func() { close(n.stopWatch) })
	n.watchWG.Wait()
	n.fwd.closeAll()
	var shutdownErr error
	if err := n.Raft.Shutdown().Error(); err != nil {
		shutdownErr = fmt.Errorf("raft shutdown: %w", err)
	}
	if err := n.logStore.Close(); err != nil {
		shutdownErr = errors.Join(shutdownErr, fmt.Errorf("raft.db close: %w", err))
	}
	return shutdownErr
}
