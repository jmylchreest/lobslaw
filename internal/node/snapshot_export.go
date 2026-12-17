package node

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"filippo.io/age"

	"github.com/jmylchreest/lobslaw/internal/archive"
	"github.com/jmylchreest/lobslaw/internal/backup"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/singleton"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

const snapshotExporterName = "snapshot-exporter"

// DECISION: generations live in a subdirectory so they never mix with other files on the mount (the init template once pointed it at raft's own snapshots dir).
const snapshotExportDir = "lobslaw-snapshots"

// snapshotExportFirstRun is how long a new leader waits before its first export, so boot and election settle first.
const snapshotExportFirstRun = 30 * time.Second

// snapshotExporter writes encrypted backup generations, the format `lobslaw backup create` writes and `lobslaw backup restore` reads.
type snapshotExporter struct {
	log        *slog.Logger
	target     string
	resolve    func(label string) (string, error)
	records    func(context.Context) ([]archive.Record, error)
	recipients []age.Recipient
	retention  backup.Retention
	interval   time.Duration
	firstRun   time.Duration
	version    string
	sourceID   string
	running    atomic.Bool
	last       atomic.Pointer[gateway.ConfigSnapshotRun]
	// raftDirs are node-owned directories an export must never be written inside or around.
	raftDirs   []string
	refusedLog atomic.Bool
}

var errSnapshotTargetInRaftDir = errors.New("snapshot target overlaps the Raft data directory")

// overlaps reports whether a equals, contains or is inside b.
func overlaps(a, b string) bool {
	inside := func(parent, child string) bool {
		rel, err := filepath.Rel(parent, child)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	return inside(a, b) || inside(b, a)
}

// realPath resolves symlinks in the longest existing prefix and keeps the rest as written.
func realPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	rest := ""
	for cur := abs; ; {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(real, rest), nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs, nil
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// checkTarget refuses a mount that is, holds or sits inside a node-owned Raft directory.
func (e *snapshotExporter) checkTarget(root string) error {
	real, err := realPath(root)
	if err != nil {
		return err
	}
	for _, dir := range e.raftDirs {
		guarded, err := realPath(dir)
		if err != nil {
			return err
		}
		if overlaps(real, guarded) {
			if e.refusedLog.CompareAndSwap(false, true) {
				e.log.Error("snapshot export refused: the target mount overlaps the Raft snapshot directory; point the mount path at a separate directory (for example <data>/backups) or an s3/r2 mount",
					"target", e.target, "path", real, "raft_dir", guarded)
			}
			return fmt.Errorf("%w: %s", errSnapshotTargetInRaftDir, real)
		}
	}
	return nil
}

// snapshotConfigView is the static half of the console's snapshot section.
func (n *Node) snapshotConfigView() gateway.ConfigSnapshotView {
	s := n.cfg.SnapshotExport.WithDefaults()
	view := gateway.ConfigSnapshotView{
		Target: n.cfg.SnapshotTarget, Interval: s.Interval.String(), KeepLast: s.KeepLast, Recipients: len(s.Recipients),
	}
	if s.KeepWithin > 0 {
		view.KeepWithin = s.KeepWithin.String()
	}
	return view
}

// ensureSnapshotMountDir creates the snapshot target's local mount path when it is inside the data directory.
func (n *Node) ensureSnapshotMountDir() {
	label := snapshotMountLabel(n.cfg.SnapshotTarget)
	if label == "" || n.cfg.DataDir == "" {
		return
	}
	for _, m := range n.cfg.Storage.Mounts {
		if m.Label != label || m.Type != "local" || m.Path == "" {
			continue
		}
		path, err := realPath(m.Path)
		if err != nil {
			return
		}
		data, err := realPath(n.cfg.DataDir)
		if err != nil {
			return
		}
		// DECISION: only a path strictly inside the data directory is created, so a mistyped path elsewhere stays an error.
		if rel, err := filepath.Rel(data, path); err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return
		}
		if err := os.MkdirAll(path, 0o700); err != nil {
			n.log.Warn("snapshot target directory not created", "path", path, "err", err)
		}
		return
	}
}

// snapshotMountLabel accepts both "storage:<label>" and a bare label.
func snapshotMountLabel(target string) string {
	return strings.TrimPrefix(target, "storage:")
}

// DECISION: a target without recipients boots and logs one ERROR; refusing would break every deployment that upgrades with only a target.
func (n *Node) startSnapshotExport(ctx context.Context) {
	snap := n.cfg.SnapshotExport.WithDefaults()
	if n.cfg.SnapshotTarget == "" || n.cfg.RestoreMode || !slices.Contains(n.cfg.Functions, types.FunctionMemory) {
		return
	}
	if len(snap.Recipients) == 0 {
		n.log.Error("snapshot export disabled: memory.snapshot.recipients is empty, so no backups are written to the snapshot target; add an age public key (age1...)",
			"target", n.cfg.SnapshotTarget)
		return
	}
	if n.store == nil || n.leaderGate == nil || n.storageMgr == nil {
		return
	}
	recipients, err := snap.ParseRecipients()
	if err != nil {
		n.log.Error("snapshot export disabled", "target", n.cfg.SnapshotTarget, "err", err)
		return
	}
	e := &snapshotExporter{
		log:        n.log,
		target:     n.cfg.SnapshotTarget,
		resolve:    n.storageMgr.Resolve,
		raftDirs:   []string{filepath.Join(n.cfg.DataDir, memory.SnapshotDir)},
		records:    n.store.ArchiveRecords,
		recipients: recipients,
		retention:  backup.Retention{KeepLast: snap.KeepLast, KeepWithin: snap.KeepWithin},
		interval:   snap.Interval,
		firstRun:   snapshotExportFirstRun,
		version:    n.cfg.Version,
		sourceID:   os.Getenv("LOBSLAW_ARCHIVE_SOURCE_ID"),
	}
	n.snapshotExp.Store(e)
	n.log.Info("snapshot export enabled", "target", e.target, "interval", e.interval)
	go func() {
		err := singleton.Run(ctx, n.leaderGate, snapshotExporterName, n.log, e.loop)
		if err != nil && ctx.Err() == nil {
			n.log.Warn("snapshot exporter stopped", "err", err)
		}
	}()
}

// loop runs until ctx is cancelled, which singleton.Run does on shutdown and on losing leadership.
func (e *snapshotExporter) loop(ctx context.Context) error {
	timer := time.NewTimer(e.firstRun)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
		if err := e.runOnce(ctx); err != nil && ctx.Err() == nil && !errors.Is(err, errSnapshotTargetInRaftDir) {
			e.log.Warn("snapshot export failed", "target", e.target, "err", err)
		}
		timer.Reset(e.interval)
	}
}

// runOnce exports and records the outcome; a call that overlaps a running one is skipped.
func (e *snapshotExporter) runOnce(ctx context.Context) error {
	if !e.running.CompareAndSwap(false, true) {
		e.log.Warn("snapshot export skipped: previous run still in progress", "target", e.target)
		return nil
	}
	defer e.running.Store(false)
	run := gateway.ConfigSnapshotRun{At: time.Now().UTC()}
	err := e.export(ctx, &run)
	if err != nil {
		run.Error = trimSnapshotError(err.Error())
	} else {
		run.OK = true
	}
	e.last.Store(&run)
	return err
}

// trimSnapshotError bounds what the console shows of a failure.
func trimSnapshotError(msg string) string {
	const limit = 200
	if len(msg) > limit {
		return msg[:limit] + "..."
	}
	return msg
}

// export writes one generation then prunes.
func (e *snapshotExporter) export(ctx context.Context, run *gateway.ConfigSnapshotRun) error {

	root, err := e.resolve(snapshotMountLabel(e.target))
	if err != nil {
		return fmt.Errorf("resolve target: %w", err)
	}
	if err := e.checkTarget(root); err != nil {
		return err
	}
	path := filepath.Join(root, snapshotExportDir)
	if err := os.MkdirAll(path, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	if err := e.checkTarget(path); err != nil {
		return err
	}
	records, err := e.records(ctx)
	if err != nil {
		return fmt.Errorf("read records: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	snapshot := archive.Snapshot{Records: records, Manifest: memory.NewArchiveManifest(e.version)}
	if snapshot.Manifest.SourceID, err = archive.SourceIdentity(snapshot.Manifest, e.sourceID); err != nil {
		return err
	}
	repo := backup.Repository{Path: path}
	generation, err := repo.Create(snapshot, e.recipients...)
	if err != nil {
		return fmt.Errorf("write generation: %w", err)
	}
	run.GenerationID = generation.Manifest.SnapshotID
	e.log.Info("snapshot exported", "target", e.target, "snapshot_id", generation.Manifest.SnapshotID, "records", len(records))
	plan, err := repo.PlanPrune(e.retention, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("plan prune: %w", err)
	}
	if len(plan) > 0 {
		if err := repo.Prune(plan); err != nil {
			return fmt.Errorf("prune: %w", err)
		}
		e.log.Info("snapshot generations pruned", "target", e.target, "removed", len(plan))
	}
	if kept, err := repo.List(); err == nil {
		run.GenerationsKept = len(kept)
	}
	return nil
}
