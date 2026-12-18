package node

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"time"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/singleton"
	"github.com/jmylchreest/lobslaw/internal/storage"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/pkg/config"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

const storageReconcileTimeout = 30 * time.Second

const storageSeederName = "storage-seeder"

// startStorageSeeding re-runs the config mount seed whenever this node gains leadership, so a node that was a follower at startup still records its mounts.
func (n *Node) startStorageSeeding(ctx context.Context) {
	if n.storageSvc == nil || n.leaderGate == nil {
		return
	}
	go func() {
		err := singleton.Run(ctx, n.leaderGate, storageSeederName, n.log, func(ctx context.Context) error {
			if err := n.seedStorageMountsFromConfig(ctx); err != nil {
				n.log.Warn("storage: seed from config failed", "err", err)
			}
			<-ctx.Done()
			return nil
		})
		if err != nil && ctx.Err() == nil {
			n.log.Warn("storage seeder stopped", "err", err)
		}
	}()
}

func (n *Node) seedStorageMountsFromConfig(ctx context.Context) error {
	// Populate the MountResolver independent of Raft leadership —
	// every node needs local label → path resolution for fs tools,
	// even followers that aren't responsible for propagating
	// writes.
	n.refreshMountResolver()

	if n.storageSvc == nil || n.store == nil {
		return nil
	}
	if !n.raft.IsLeader() {
		return nil
	}
	seeded := []string{}
	for _, m := range n.cfg.Storage.Mounts {
		if m.Label == "" || m.Type == "" {
			continue
		}
		if _, err := n.store.Get(memory.BucketStorageMounts, m.Label); err == nil {
			continue
		}
		req := &lobslawv1.AddMountRequest{Mount: mountToProto(m)}
		if _, err := n.storageSvc.AddMount(ctx, req); err != nil {
			return fmt.Errorf("seed mount %q: %w", m.Label, err)
		}
		n.log.Debug("storage: seeded mount from config",
			"label", m.Label, "type", m.Type, "path", m.Path)
		seeded = append(seeded, m.Label)
	}
	if len(seeded) > 0 {
		n.log.Info("storage: seeded mounts from config", "count", len(seeded), "labels", seeded)
	}
	return nil
}

// refreshMountResolver rebuilds the local mount-label → path map
// from [[storage.mounts]]. Called during boot + when config hot-
// reloads. Only handles local-type mounts today (the fs builtins
// are local-filesystem anyway); remote-backend mounts (S3, rclone)
// are addressed by a different surface.
func (n *Node) refreshMountResolver() {
	if n.mountResolver == nil {
		n.mountResolver = tools.NewMountResolver()
	}
	var untrusted []string
	for _, m := range n.cfg.Storage.Mounts {
		if !m.Untrusted || m.Label == "" {
			continue
		}
		switch m.Type {
		case "local":
			if m.Path != "" {
				untrusted = append(untrusted, m.Path)
			}
		case "nfs", "rclone":
			untrusted = append(untrusted, filepath.Join(storage.DefaultMountRoot, m.Label))
		}
	}
	// Exposure roots grant no filesystem access, including for remote mounts inside local ones.
	n.mountResolver.SetUntrustedRoots(untrusted)
	// Inbound attachments are written by anyone who can message the bot.
	n.mountResolver.SetInboundRoots([]string{n.incomingDir()})

	for _, m := range n.cfg.Storage.Mounts {
		if m.Label == "" || m.Type != "local" || m.Path == "" {
			continue
		}
		mode, err := tools.ParseMountMode(m.Mode)
		if err != nil {
			n.log.Warn("storage mount has invalid mode; defaulting to read-only",
				"label", m.Label, "mode", m.Mode, "error", err)
			mode = tools.MountMode{Read: true}
		}
		n.mountResolver.Register(m.Label, m.Path, mode, m.Excludes)
	}
	tools.SetActiveMountResolver(n.mountResolver)
}

// seedDefaultPolicyRules writes a platform-trusted allow rule for
// every stdlib builtin tool. Without these, the default-deny posture
// blocks current_time (and every future stdlib addition) — the LLM
// calls the tool correctly, the executor denies it, and the model
// apologises to the user. Platform builtins are Go code inside the
// trust boundary; denying them by default is theater.
//
// Rules are idempotent: deterministic IDs of the form
// "lobslaw-builtin-<tool>", Priority 1 so operator rules at higher
// priority win. An operator who wants to deny current_time for a
// specific scope writes subject=<scope> effect=deny priority=10.
//
// Only runs on the Raft leader — followers get these entries via
// replication. No-op on nodes without a Raft stack.

// mountToProto converts one [[storage.mounts]] entry into the
// replicated form the backends are handed.
//
// Everything past label/type/path/bucket has to survive this
// conversion. Dropping it does not degrade a mount, it makes one
// impossible: the
// rclone backend refuses a mount whose remote is empty and the NFS
// backend refuses one with no server or export — and there were no
// config keys to set any of them with. So a `type = "rclone"` or
// `type = "nfs"` mount declared in TOML could never start, and the
// endpoint and credentials written beside it reached nothing.
func mountToProto(m config.StorageMountConfig) *lobslawv1.StorageMount {
	return &lobslawv1.StorageMount{
		Label:   m.Label,
		Type:    m.Type,
		Path:    m.Path,
		Bucket:  m.Bucket,
		Server:  m.Server,
		Export:  m.Export,
		Remote:  m.Remote,
		Options: maps.Clone(m.Options),

		// Cloned, not aliased. The config is hot-reloadable and this
		// map is about to be replicated; sharing the backing store
		// would let a reload mutate a raft payload.

	}
}

func (n *Node) reconcileStorage(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, storageReconcileTimeout)
	defer cancel()
	if err := n.storageSvc.Reconcile(ctx); err != nil {
		n.log.Warn("storage: reconcile failed", "err", err)
	}
}

func (n *Node) runStorageReconciler(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-n.storageChanges:
			n.reconcileStorage(ctx)
		}
	}
}
