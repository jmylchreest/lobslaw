package node

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"filippo.io/age"

	"github.com/jmylchreest/lobslaw/internal/archive"
	"github.com/jmylchreest/lobslaw/internal/backup"
	"github.com/jmylchreest/lobslaw/internal/singleton"
	"github.com/jmylchreest/lobslaw/internal/storage"
	storagelocal "github.com/jmylchreest/lobslaw/internal/storage/local"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type fixedLeader bool

func (f fixedLeader) IsLeader() bool { return bool(f) }

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func testExporter(t *testing.T, root string, recipient age.Recipient) *snapshotExporter {
	t.Helper()
	records := []archive.Record{
		{Kind: "documents", ID: "a", Data: []byte(`{"id":"a","text":"one"}`)},
		{Kind: "documents", ID: "b", Data: []byte(`{"id":"b","text":"two"}`)},
	}
	return &snapshotExporter{
		log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		target:     "storage:snaps",
		resolve:    func(string) (string, error) { return root, nil },
		records:    func(context.Context) ([]archive.Record, error) { return records, nil },
		recipients: []age.Recipient{recipient},
		retention:  backup.Retention{KeepLast: 24},
		interval:   time.Hour,
		firstRun:   time.Second,
		version:    "test",
	}
}

func TestSnapshotExportRoundTripsThroughBackupRepository(t *testing.T) {
	t.Parallel()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	e := testExporter(t, root, id.Recipient())
	if err := e.runOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	repo := backup.Repository{Path: filepath.Join(root, snapshotExportDir)}
	generations, err := repo.List()
	if err != nil || len(generations) != 1 {
		t.Fatalf("generations = %d, err = %v; want 1", len(generations), err)
	}
	got, err := repo.Read(generations[0].Manifest.SnapshotID, id)
	if err != nil {
		t.Fatalf("restore read path: %v", err)
	}
	if len(got.Records) != 2 {
		t.Fatalf("records = %d, want 2", len(got.Records))
	}
	if got.Manifest.SourceVersion != "test" || len(got.Manifest.Omissions) == 0 {
		t.Errorf("manifest = %+v", got.Manifest)
	}
	other, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Read(generations[0].Manifest.SnapshotID, other); err == nil {
		t.Fatal("generation decrypted with an unrelated identity")
	}
}

func TestSnapshotExportRetentionKeepsPinned(t *testing.T) {
	t.Parallel()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	e := testExporter(t, root, id.Recipient())
	e.retention = backup.Retention{KeepLast: 2}
	repo := backup.Repository{Path: filepath.Join(root, snapshotExportDir)}
	var pinned string
	for i := range 5 {
		if err := e.runOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			gens, err := repo.List()
			if err != nil || len(gens) != 1 {
				t.Fatalf("list = %d, %v", len(gens), err)
			}
			pinned = gens[0].Manifest.SnapshotID
			if err := repo.Pin(pinned, true); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	gens, err := repo.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(gens) != 3 {
		t.Fatalf("generations = %d, want 2 newest plus 1 pinned", len(gens))
	}
	found := false
	for _, g := range gens {
		found = found || g.Manifest.SnapshotID == pinned
	}
	if !found {
		t.Fatal("pinned generation was pruned")
	}
}

func TestSnapshotExportSkipsOverlappingRun(t *testing.T) {
	t.Parallel()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	e := testExporter(t, t.TempDir(), id.Recipient())
	var calls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	e.records = func(context.Context) ([]archive.Record, error) {
		calls.Add(1)
		close(entered)
		<-release
		return []archive.Record{{Kind: "documents", ID: "a", Data: []byte(`{"id":"a"}`)}}, nil
	}
	done := make(chan error, 1)
	go func() { done <- e.runOnce(t.Context()) }()
	<-entered
	if err := e.runOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("records read %d times, want 1", calls.Load())
	}
}

func TestSnapshotExportFollowerDoesNotExport(t *testing.T) {
	t.Parallel()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	e := testExporter(t, root, id.Recipient())
	e.firstRun = time.Millisecond
	var calls atomic.Int32
	e.records = func(context.Context) ([]archive.Record, error) {
		calls.Add(1)
		return nil, errors.New("must not be read")
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- singleton.Run(ctx, singleton.NewLeaderGate(fixedLeader(false)), snapshotExporterName, e.log, e.loop)
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done
	if calls.Load() != 0 {
		t.Fatalf("follower read records %d times", calls.Load())
	}
}

func TestSnapshotExportHonoursInterval(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		id, err := age.GenerateX25519Identity()
		if err != nil {
			t.Fatal(err)
		}
		e := testExporter(t, t.TempDir(), id.Recipient())
		e.firstRun = 30 * time.Second
		e.interval = time.Hour
		var calls atomic.Int32
		e.records = func(context.Context) ([]archive.Record, error) {
			calls.Add(1)
			return []archive.Record{{Kind: "documents", ID: "a", Data: []byte(`{"id":"a"}`)}}, nil
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = e.loop(ctx)
		}()
		time.Sleep(29 * time.Second)
		synctest.Wait()
		if calls.Load() != 0 {
			t.Fatalf("ran %d times before the first-run delay", calls.Load())
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatalf("calls after first run = %d, want 1", calls.Load())
		}
		time.Sleep(59 * time.Minute)
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatalf("ran again before the interval: %d", calls.Load())
		}
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if calls.Load() != 2 {
			t.Fatalf("calls after one interval = %d, want 2", calls.Load())
		}
		cancel()
		<-done
	})
}

func TestStartSnapshotExportWithoutRecipientsLogsOnceAndWritesNothing(t *testing.T) {
	t.Parallel()
	logs := &lockedBuffer{}
	root := t.TempDir()
	n := &Node{
		log: slog.New(slog.NewTextHandler(logs, nil)),
		cfg: Config{
			Functions:      []types.NodeFunction{types.FunctionMemory},
			SnapshotTarget: "storage:snaps",
			SnapshotExport: config.SnapshotConfig{},
		},
	}
	n.startSnapshotExport(t.Context())
	if got := strings.Count(logs.String(), "level=ERROR"); got != 1 {
		t.Fatalf("ERROR lines = %d, want 1: %s", got, logs.String())
	}
	if !strings.Contains(logs.String(), "memory.snapshot.recipients") {
		t.Errorf("error does not name the missing key: %s", logs.String())
	}
	if matches, _ := filepath.Glob(filepath.Join(root, "*")); len(matches) != 0 {
		t.Fatalf("wrote %v", matches)
	}
}

func TestSnapshotExportRecordsLastRun(t *testing.T) {
	t.Parallel()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	e := testExporter(t, t.TempDir(), id.Recipient())
	if err := e.runOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if last := e.last.Load(); last == nil || !last.OK || last.GenerationID == "" || last.GenerationsKept != 1 {
		t.Fatalf("last after success = %+v", last)
	}
	e.records = func(context.Context) ([]archive.Record, error) { return nil, errors.New(strings.Repeat("x", 500)) }
	if err := e.runOnce(t.Context()); err == nil {
		t.Fatal("expected failure")
	}
	last := e.last.Load()
	if last.OK || last.Error == "" || len(last.Error) > 210 {
		t.Fatalf("last after failure = %+v", last)
	}
}

func TestSnapshotConfigViewCountsRecipientsOnly(t *testing.T) {
	t.Parallel()
	n := &Node{cfg: Config{SnapshotTarget: "storage:x", SnapshotExport: config.SnapshotConfig{Recipients: []string{"age1secretkeymaterial"}}}}
	view := n.snapshotConfigView()
	if view.Recipients != 1 || view.Interval != "1h0m0s" || view.KeepLast != 24 || view.Target != "storage:x" {
		t.Fatalf("view = %+v", view)
	}
}

func TestSnapshotExportRefusesRaftSnapshotDirectory(t *testing.T) {
	t.Parallel()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	raftDir := filepath.Join(data, "snapshots")
	if err := os.MkdirAll(filepath.Join(raftDir, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(raftDir, link); err != nil {
		t.Fatal(err)
	}
	safe := filepath.Join(data, "backups")
	if err := os.MkdirAll(safe, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, root := range map[string]string{"same": raftDir, "inside": filepath.Join(raftDir, "nested"), "symlink": link, "parent": data} {
		t.Run(name, func(t *testing.T) {
			logs := &lockedBuffer{}
			e := testExporter(t, root, id.Recipient())
			e.log = slog.New(slog.NewTextHandler(logs, nil))
			e.raftDirs = []string{raftDir}
			for range 2 {
				if err := e.runOnce(t.Context()); !errors.Is(err, errSnapshotTargetInRaftDir) {
					t.Fatalf("runOnce = %v, want refusal", err)
				}
			}
			if strings.Count(logs.String(), "level=ERROR") != 1 || !strings.Contains(logs.String(), "separate directory") {
				t.Fatalf("want one ERROR naming the fix: %s", logs.String())
			}
			if last := e.last.Load(); last == nil || last.OK || last.Error == "" {
				t.Fatalf("last = %+v", last)
			}
			if _, err := os.Stat(filepath.Join(root, snapshotExportDir)); err == nil {
				t.Fatal("export directory was created")
			}
		})
	}
	e := testExporter(t, safe, id.Recipient())
	e.raftDirs = []string{raftDir}
	if err := e.runOnce(t.Context()); err != nil {
		t.Fatalf("separate directory refused: %v", err)
	}
}

func TestSnapshotExportKeepLastIsAFloorBesideKeepWithin(t *testing.T) {
	t.Parallel()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	e := testExporter(t, root, id.Recipient())
	e.retention = backup.Retention{KeepLast: 2, KeepWithin: time.Nanosecond}
	for range 4 {
		if err := e.runOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	gens, err := (backup.Repository{Path: filepath.Join(root, snapshotExportDir)}).List()
	if err != nil || len(gens) != 2 {
		t.Fatalf("generations = %d, %v; want the keep_last floor of 2", len(gens), err)
	}
}

func TestSnapshotTargetDirCreatedInsideDataDirAndExports(t *testing.T) {
	t.Parallel()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	mount := filepath.Join(data, "backups")
	n := &Node{
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		cfg: Config{
			DataDir:        data,
			SnapshotTarget: "storage:local-snapshots",
			Storage:        config.StorageConfig{Mounts: []config.StorageMountConfig{{Label: "local-snapshots", Type: "local", Path: mount}}},
		},
	}
	n.ensureSnapshotMountDir()
	info, err := os.Stat(mount)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("mount dir = %v, %v; want created 0700", info, err)
	}
	mgr := storage.NewManager()
	m, err := storagelocal.New(storagelocal.Config{Label: "local-snapshots", Source: mount})
	if err != nil {
		t.Fatalf("local mount: %v", err)
	}
	if err := mgr.Register(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	e := testExporter(t, "", id.Recipient())
	e.resolve = mgr.Resolve
	e.target = "storage:local-snapshots"
	e.raftDirs = []string{filepath.Join(data, "snapshots")}
	if err := e.runOnce(t.Context()); err != nil {
		t.Fatalf("fresh deployment export: %v", err)
	}

	outside := filepath.Join(t.TempDir(), "typo")
	n.cfg.Storage.Mounts[0].Path = outside
	n.ensureSnapshotMountDir()
	if _, err := os.Stat(outside); err == nil {
		t.Fatal("a path outside the data directory was created")
	}
}

func TestSnapshotExportRefusesSymlinkedSubdirectory(t *testing.T) {
	t.Parallel()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	raftDir := filepath.Join(data, "snapshots")
	if err := os.MkdirAll(raftDir, 0o700); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Symlink(raftDir, filepath.Join(root, snapshotExportDir)); err != nil {
		t.Fatal(err)
	}
	e := testExporter(t, root, id.Recipient())
	e.raftDirs = []string{raftDir}
	if err := e.runOnce(t.Context()); !errors.Is(err, errSnapshotTargetInRaftDir) {
		t.Fatalf("runOnce = %v, want refusal", err)
	}
	if entries, _ := os.ReadDir(raftDir); len(entries) != 0 {
		t.Fatalf("wrote into the Raft directory: %v", entries)
	}
}
