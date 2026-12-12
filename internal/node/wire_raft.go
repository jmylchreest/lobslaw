package node

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jmylchreest/lobslaw/internal/dataformat"
	"github.com/jmylchreest/lobslaw/internal/discovery"
	"github.com/jmylchreest/lobslaw/internal/grpcinterceptors"
	"github.com/jmylchreest/lobslaw/internal/logging"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/singleton"
	"github.com/jmylchreest/lobslaw/pkg/rafttransport"
)

func (n *Node) wireRaft(advertise string) error {
	manifest, err := dataformat.ReadManifest(n.cfg.DataDir)
	if err != nil {
		return err
	}
	if manifest.RestoreRequired && !n.cfg.RestoreMode {
		return fmt.Errorf("copied physical data requires memory.restore_mode=true; inspect pending work before explicitly accepting recovery")
	}

	unprotect, err := policy.ProtectRaftPaths(n.cfg.DataDir)
	if err != nil {
		return fmt.Errorf("protect raft paths: %w", err)
	}
	n.unprotectRaftPaths = unprotect
	store, startupData, err := memory.OpenNodeStore(n.cfg.DataDir, n.cfg.MemoryKey)
	if err != nil {
		return fmt.Errorf("open state.db: %w", err)
	}
	n.log.Info("startup data compatibility checked",
		"stored_format", startupData.Before.Version,
		"active_format", startupData.After.Version,
		"migrated", startupData.Migrated,
		"backup", startupData.Backup,
	)
	fsm := memory.NewFSM(store)

	transport, err := rafttransport.New(rafttransport.Config{
		LocalAddr: raft.ServerAddress(advertise),
		DialOpts:  []grpc.DialOption{grpc.WithTransportCredentials(n.cfg.Creds.ClientCreds()), grpc.WithChainUnaryInterceptor(grpcinterceptors.DataFormatClient(n.dataContract)), grpc.WithChainStreamInterceptor(grpcinterceptors.DataFormatStreamClient(n.dataContract))},
	})
	if err != nil {
		_ = store.Close()
		return fmt.Errorf("rafttransport.New: %w", err)
	}
	transport.Register(grpcinterceptors.PersistenceRegistrar{ServiceRegistrar: n.server})

	rNode, err := memory.NewRaft(memory.RaftConfig{
		NodeID:    n.cfg.NodeID,
		LocalAddr: raft.ServerAddress(advertise),
		DataDir:   n.cfg.DataDir,
		// Bootstrap is decided by the orchestration in Start() after
		// the gRPC listener is up and a join attempt has run; we
		// never let NewRaft auto-bootstrap a fresh cluster.
		Bootstrap: false,
		Transport: transport.RaftTransport(),
		Logger:    n.log,
	}, fsm)
	if err != nil {
		_ = store.Close()
		return fmt.Errorf("memory.NewRaft: %w", err)
	}

	n.store = store
	n.fsm = fsm
	n.transport = transport
	n.raft = rNode

	// Writes that arrive on a follower are forwarded to the leader
	// rather than refused. The Raft transport shares this gRPC server,
	// so the raft.ServerAddress we forward to is dialable as-is with
	// the same cluster mTLS credentials — no separate address book.
	rNode.SetLeaderDialer(memory.LeaderDialer(n.dialer()))

	// Leader-pinned singleton coordinator. Constructed here because
	// it needs the raft handle to seed initial state and to receive
	// transitions. Workloads that want exactly-one-owner semantics
	// (telegram polling today; future: dream cycles, reindex) take
	// this gate from n.leaderGate.
	n.leaderGate = singleton.NewLeaderGate(rNode)
	// wasLeader makes the scheduler nudge below fire on the TRANSITION
	// into leadership rather than on every report of it.
	//
	// publishLeadership runs on a 1s reconciliation ticker, and its
	// comment says over-firing is cheap. It is, for the LeaderGate,
	// which drops a publish whose value has not changed. It was not for
	// the scheduler: Notify has no such check, so a leader woke its own
	// scheduler once a second, forever.
	//
	// A wake restarts the sleep-until-due timer from scratch, so one
	// arriving every second means a 60s timer never expires. fireDue
	// was never reached — 0 attempts in three minutes, on a node that
	// was leader the whole time — the post-election barrier never
	// completed, and nothing scheduled ran until the next due time
	// happened to fall within one second, which is why tasks fired
	// exactly on the hour and never between.
	var wasLeader atomic.Bool
	rNode.SetLeadershipCallback(func(isLeader bool) {
		n.leaderGate.Publish(isLeader)
		// Wake the scheduler on leadership gain so the new leader
		// doesn't sleep MaxSleep before scanning past-due records.
		// Followers' scheduler loops sleep MaxSleep — without this
		// nudge they'd miss the chance to fire anything that was
		// already overdue at the moment of promotion.
		if was := wasLeader.Swap(isLeader); isLeader && !was && n.scheduler != nil {
			n.scheduler.Notify()
		}
	})
	return nil
}

// establishRaftMembership runs the bootstrap/join decision tree.
// (1) Existing state + we're in config → resume.
// (2) Existing state + we're NOT in config → fail-fast (orphan; data
// dir came from a different identity). (3) No state + seeds → try
// JoinCluster (AddMember w/ leader redirect) until BootstrapTimeout,
// then WaitForConfigInclusion. (4) No state + no/failed seeds +
// cfg.Bootstrap → solo bootstrap. (5) No state + cfg.Bootstrap=false
// → fail-fast. Cases 4/5 protect against split-brain: production
// joiners run with Bootstrap=false so a startup-time partition
// can't create two independent clusters.
func (n *Node) establishRaftMembership(ctx context.Context) error {
	timeout := n.cfg.BootstrapTimeout
	if timeout <= 0 {
		timeout = defaultRaftJoinTimeout
	}

	if n.raft.HadStateOnBoot() {
		if n.raft.IsInConfiguration() {
			n.log.Info("raft: resuming with existing state",
				"node_id", n.cfg.NodeID,
				"servers", formatServers(n.raft.ConfigurationServers()))
			if old, committed := n.raft.CommittedSelfAddress(); !committed || old != raft.ServerAddress(n.advertise) {
				if old != raft.ServerAddress(n.advertise) {
					n.log.Info("raft: reconciling changed advertise address", "old_address", old, "new_address", n.advertise)
				}
				join := func(ctx context.Context, seeds []string) error {
					// Report each failed attempt once in the reconciliation loop.
					ctx = logging.Into(ctx, slog.New(slog.DiscardHandler))
					return n.discCli.JoinCluster(ctx, seeds, discovery.DefaultDialTimeout)
				}
				go func() {
					_ = reconcileRaftAddress(ctx, n.raft, raft.ServerID(n.cfg.NodeID), raft.ServerAddress(n.advertise), join, raftAddressRetryInterval, n.log)
				}()
			}
			return nil
		}
		return fmt.Errorf("raft data dir at %q has prior state but does not list this node (%q) as a voter — current servers: %v. "+
			"this typically means the data dir was carried over from a different node identity; "+
			"either point at a clean data dir, or wipe raft.db + snapshots/ to start fresh",
			n.cfg.DataDir, n.cfg.NodeID, formatServers(n.raft.ConfigurationServers()))
	}

	// Virgin data dir from here on. Combine the operator-supplied
	// seed list with anything the broadcaster has heard so far —
	// either source is enough to find a peer to dial. Brief wait
	// (≤2s) gives the broadcast listener a chance to populate the
	// registry on container/LAN startups where everyone races up.
	candidates := n.collectJoinCandidates(ctx, joinCandidateWait)
	if len(candidates) > 0 {
		joinCtx, cancel := context.WithTimeout(ctx, timeout)
		err := n.discCli.JoinCluster(joinCtx, candidates, discovery.DefaultDialTimeout)
		cancel()
		if err == nil {
			waitCtx, waitCancel := context.WithTimeout(ctx, timeout)
			defer waitCancel()
			if err := n.raft.WaitForConfigInclusion(waitCtx, membershipPollInterval); err != nil {
				return fmt.Errorf("joined via candidates but never observed self in committed config within %s: %w", timeout, err)
			}
			n.log.Info("raft: joined existing cluster",
				"node_id", n.cfg.NodeID,
				"candidates", candidates)
			return nil
		}
		if status.Code(err) == codes.FailedPrecondition {
			return fmt.Errorf("refusing bootstrap after incompatible peer rejected join: %w", err)
		}
		n.log.Warn("raft: join via discovered candidates failed",
			"err", err,
			"candidates", candidates,
			"will_bootstrap", n.cfg.Bootstrap)
	}

	if !n.cfg.Bootstrap {
		return fmt.Errorf("no existing raft state, no seed or broadcast peer reachable, and bootstrap=false — refusing to form a fresh cluster on my own. "+
			"either set [discovery] seed_nodes / broadcast=true with a reachable peer, or set [cluster] bootstrap=true to allow solo-bootstrap (candidates=%v)",
			candidates)
	}

	if err := n.raft.BootstrapSelf(); err != nil {
		return fmt.Errorf("solo bootstrap: %w", err)
	}
	n.log.Info("raft: bootstrapped a new cluster as sole voter",
		"node_id", n.cfg.NodeID,
		"reason", bootstrapReason(candidates))
	return nil
}

type raftAddressMembership interface {
	IsLeader() bool
	LeaderAddress() raft.ServerAddress
	ConfigurationServers() []raft.Server
	CommittedSelfAddress() (raft.ServerAddress, bool)
	AddVoterContext(context.Context, raft.ServerID, raft.ServerAddress) error
}

func reconcileRaftAddress(ctx context.Context, member raftAddressMembership, id raft.ServerID, addr raft.ServerAddress, join func(context.Context, []string) error, retry time.Duration, log *slog.Logger) error {
	old, _ := member.CommittedSelfAddress()
	ticker := time.NewTicker(retry)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		recorded, committed := member.CommittedSelfAddress()
		if committed && recorded == addr {
			if old != addr {
				log.Info("raft: advertise address reconciled", "old_address", old, "new_address", addr)
			}
			return nil
		}
		if recorded != addr {
			if err := reconcileAttempt(ctx, member, id, addr, join); err != nil {
				log.Warn("raft: advertise address reconciliation failed", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func bootstrapReason(candidates []string) string {
	if len(candidates) == 0 {
		return "no seeds configured and no broadcast peer heard"
	}
	return "all reachable candidates rejected the join (likely cold-start race; bringing nodes up sequentially avoids this)"
}

// collectJoinCandidates returns the merged set of operator-supplied
// seed_nodes and broadcast-discovered peer addresses. When the
// broadcaster is enabled, sleeps up to waitFor to give the listener
// a chance to populate the registry — typical announce interval is
// 30s but the first packet usually arrives within 1-2s of boot.
// Self is excluded; duplicates are de-duped while preserving order
// (operator seeds first, then discovered peers).
func (n *Node) collectJoinCandidates(ctx context.Context, waitFor time.Duration) []string {
	if n.broadcaster != nil && waitFor > 0 {
		select {
		case <-ctx.Done():
		case <-time.After(waitFor):
		}
	}
	seen := map[string]bool{}
	out := []string{}
	for _, s := range n.cfg.SeedNodes {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	if n.registry != nil {
		for _, p := range n.registry.List() {
			if string(p.ID) == n.cfg.NodeID {
				continue
			}
			if p.Address == "" || seen[p.Address] {
				continue
			}
			seen[p.Address] = true
			out = append(out, p.Address)
		}
	}
	return out
}

func formatServers(servers []raft.Server) []string {
	out := make([]string, 0, len(servers))
	for _, s := range servers {
		out = append(out, fmt.Sprintf("%s@%s(%s)", s.ID, s.Address, s.Suffrage))
	}
	return out
}

// reconcileAttempt gives each seed its own deadline, so one unresponsive peer cannot starve the rest.
func reconcileAttempt(ctx context.Context, member raftAddressMembership, id raft.ServerID, addr raft.ServerAddress, join func(context.Context, []string) error) error {
	if member.IsLeader() {
		attemptCtx, cancel := context.WithTimeout(ctx, discovery.DefaultDialTimeout)
		defer cancel()
		return member.AddVoterContext(attemptCtx, id, addr)
	}
	var errs []error
	for _, seed := range reconcileSeeds(member, id) {
		attemptCtx, cancel := context.WithTimeout(ctx, discovery.DefaultDialTimeout)
		err := join(attemptCtx, []string{seed})
		cancel()
		if err == nil {
			return nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", seed, err))
	}
	return errors.Join(errs...)
}

// reconcileSeeds names the leader, or the other members when no leader is known, since a moved follower may not hear from it.
func reconcileSeeds(member raftAddressMembership, id raft.ServerID) []string {
	if leader := member.LeaderAddress(); leader != "" {
		return []string{string(leader)}
	}
	var seeds []string
	for _, server := range member.ConfigurationServers() {
		if server.ID != id {
			seeds = append(seeds, string(server.Address))
		}
	}
	return seeds
}
