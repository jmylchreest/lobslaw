package node

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/hashicorp/raft"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/singleton"
	"github.com/jmylchreest/lobslaw/internal/storage"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// A [[storage.mounts]] entry has to arrive at the backend intact.
//
// It did not. seedStorageMounts copied label, type, path and bucket
// and dropped everything else, and the rclone backend refuses a mount
// whose remote is empty — so a `type = "rclone"` mount declared in
// config could never start. There was no `remote` key to set either,
// which is why nobody had noticed: the section could not express a
// working remote mount at all.

func TestTheRemoteReachesTheBackend(t *testing.T) {
	t.Parallel()
	got := mountToProto(config.StorageMountConfig{
		Label: "archive", Type: "rclone", Remote: "r2", Bucket: "backups",
	})
	if got.GetRemote() != "r2" {
		t.Errorf("remote = %q; an rclone mount with no remote cannot start", got.GetRemote())
	}
	if got.GetBucket() != "backups" || got.GetLabel() != "archive" || got.GetType() != "rclone" {
		t.Errorf("mount = %+v", got)
	}
}

// Options carry the endpoint and the credential references. The
// backend splits "_ref" keys out and resolves them as secrets, so
// dropping the map costs both the endpoint and the ability to
// authenticate.
func TestOptionsReachTheBackend(t *testing.T) {
	t.Parallel()
	got := mountToProto(config.StorageMountConfig{
		Label: "archive", Type: "rclone", Remote: "r2",
		Options: map[string]string{
			"endpoint":       "https://example.r2.cloudflarestorage.com",
			"access_key_ref": "env:R2_ACCESS_KEY",
			"secret_key_ref": "env:R2_SECRET_KEY",
		},
	})
	for key, want := range map[string]string{
		"endpoint":       "https://example.r2.cloudflarestorage.com",
		"access_key_ref": "env:R2_ACCESS_KEY",
		"secret_key_ref": "env:R2_SECRET_KEY",
	} {
		if got.GetOptions()[key] != want {
			t.Errorf("options[%q] = %q, want %q", key, got.GetOptions()[key], want)
		}
	}
}

// The config is hot-reloadable and the proto is about to be
// replicated. Sharing the map's backing store would let a later reload
// mutate a payload already handed to raft.
func TestOptionsAreClonedNotAliased(t *testing.T) {
	t.Parallel()
	src := config.StorageMountConfig{
		Label: "archive", Type: "rclone", Remote: "r2",
		Options: map[string]string{"endpoint": "https://one.example"},
	}
	got := mountToProto(src)
	src.Options["endpoint"] = "https://two.example"
	if got.GetOptions()["endpoint"] != "https://one.example" {
		t.Errorf("mutating the config changed an already-built mount: %q",
			got.GetOptions()["endpoint"])
	}
}

// A local mount declares no options, and a nil map must stay nil
// rather than becoming an empty one — the two are the same to a
// reader, but only one of them round-trips through proto equality.
func TestALocalMountNeedsNoOptions(t *testing.T) {
	t.Parallel()
	got := mountToProto(config.StorageMountConfig{
		Label: "work", Type: "local", Path: "/srv/work",
	})
	if len(got.GetOptions()) != 0 {
		t.Errorf("options = %v, want none", got.GetOptions())
	}
	if got.GetPath() != "/srv/work" {
		t.Errorf("path = %q", got.GetPath())
	}
}

// The NFS backend refuses a mount with no server or export, and there
// was no key for either — so `type = "nfs"` was as unreachable from
// config as rclone was.
func TestTheNFSServerAndExportReachTheBackend(t *testing.T) {
	t.Parallel()
	got := mountToProto(config.StorageMountConfig{
		Label: "nas", Type: "nfs", Server: "nas.local", Export: "/volume1/lobslaw",
	})
	if got.GetServer() != "nas.local" {
		t.Errorf("server = %q; an NFS mount without one cannot start", got.GetServer())
	}
	if got.GetExport() != "/volume1/lobslaw" {
		t.Errorf("export = %q; an NFS mount without one cannot start", got.GetExport())
	}
}

// A node that was a follower at startup and wins leadership later must still record its configured mounts.
func TestMountsAreSeededWhenLeadershipIsGainedAfterStartup(t *testing.T) {
	dir := t.TempDir()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.OpenStore(filepath.Join(dir, "state.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	fsm := memory.NewFSM(store)
	_, inmem := raft.NewInmemTransport("seed-node")
	rn, err := memory.NewRaft(memory.RaftConfig{
		NodeID: "seed-node", LocalAddr: "seed-node",
		DataDir: dir, Bootstrap: true, Transport: inmem,
	}, fsm)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = rn.Shutdown()
		_ = store.Close()
	})
	if err := rn.WaitForLeader(t.Context(), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc, err := storage.NewService(storage.ServiceConfig{
		Raft: rn, Store: store, FSM: fsm, Manager: storage.NewManager(), Logger: log,
		Factories: map[string]storage.BackendFactory{
			"stub": func(cfg *lobslawv1.StorageMount) (storage.Mount, error) {
				return &reconcileMount{label: cfg.Label, path: cfg.Path, start: func(context.Context) error { return nil }}, nil
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	gate := singleton.NewLeaderGate(fixedLeader(false))
	n := &Node{
		cfg:        Config{Storage: config.StorageConfig{Mounts: []config.StorageMountConfig{{Label: "snapshots", Type: "stub", Path: "/srv/snapshots"}}}},
		raft:       rn,
		store:      store,
		storageSvc: svc,
		leaderGate: gate,
		log:        log,
	}
	n.startStorageSeeding(t.Context())
	time.Sleep(100 * time.Millisecond)
	if _, err := store.Get(memory.BucketStorageMounts, "snapshots"); err == nil {
		t.Fatal("mount seeded while the gate said follower")
	}
	gate.Publish(true)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := store.Get(memory.BucketStorageMounts, "snapshots"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("mount was not seeded after gaining leadership")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
