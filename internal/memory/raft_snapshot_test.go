package memory

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/hashicorp/raft"
)

// innerSnapshots is where hashicorp's file snapshot store actually puts
// completed snapshots: one "snapshots" folder below the base lobslaw
// hands it, so <dataDir>/snapshots/snapshots/<id>/meta.json.
func innerSnapshots(dataDir string) string {
	return filepath.Join(dataDir, SnapshotDir, librarySnapshotDir)
}

// TestRaftSnapshotPresent covers the check the offline writers use to
// refuse a write the node's next start would undo: a completed snapshot
// (a directory under the store's inner snapshots/ carrying meta.json)
// means yes, a missing outer or inner directory means no, an in-progress
// *.tmp install means neither until it finishes, and a path that exists
// but is not a directory is an error so callers fail closed.
func TestRaftSnapshotPresent(t *testing.T) {
	tests := []struct {
		name    string
		arrange func(t *testing.T, dataDir string)
		want    bool
		wantErr bool
	}{
		{
			name: "no snapshots directory",
			arrange: func(t *testing.T, dataDir string) {
				// A node that has never snapshotted: nothing to create.
			},
			want: false,
		},
		{
			name: "outer snapshots present but inner missing",
			arrange: func(t *testing.T, dataDir string) {
				if err := os.MkdirAll(filepath.Join(dataDir, SnapshotDir), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			want: false,
		},
		{
			name: "empty snapshots directory",
			arrange: func(t *testing.T, dataDir string) {
				if err := os.MkdirAll(innerSnapshots(dataDir), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			want: false,
		},
		{
			name: "in-progress install does not count",
			arrange: func(t *testing.T, dataDir string) {
				tmp := filepath.Join(innerSnapshots(dataDir), "4-5-6.tmp")
				if err := os.MkdirAll(tmp, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(tmp, "meta.json"), []byte("{}"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			want: false,
		},
		{
			name: "completed snapshot counts",
			arrange: func(t *testing.T, dataDir string) {
				// Create the snapshot the way the node does: hand the store
				// the base and let it append its own snapshots/ folder.
				store, err := raft.NewFileSnapshotStore(filepath.Join(dataDir, SnapshotDir), 1, io.Discard)
				if err != nil {
					t.Fatalf("create snapshot store: %v", err)
				}
				sink, err := store.Create(raft.SnapshotVersionMax, 6, 5, raft.Configuration{}, 0, nil)
				if err != nil {
					t.Fatalf("create snapshot: %v", err)
				}
				if _, err := sink.Write([]byte("snapshot body")); err != nil {
					t.Fatalf("write snapshot: %v", err)
				}
				if err := sink.Close(); err != nil {
					t.Fatalf("close snapshot: %v", err)
				}
			},
			want: true,
		},
		{
			name: "snapshots path is a file",
			arrange: func(t *testing.T, dataDir string) {
				if err := os.WriteFile(filepath.Join(dataDir, SnapshotDir), []byte("not a directory"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: true,
		},
		{
			name: "inner snapshots is a file",
			arrange: func(t *testing.T, dataDir string) {
				if err := os.MkdirAll(filepath.Join(dataDir, SnapshotDir), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(innerSnapshots(dataDir), []byte("not a directory"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := t.TempDir()
			tc.arrange(t, dataDir)

			got, err := RaftSnapshotPresent(dataDir)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("RaftSnapshotPresent(%q) = %v, want error", dataDir, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("RaftSnapshotPresent(%q) unexpected error: %v", dataDir, err)
			}
			if got != tc.want {
				t.Fatalf("RaftSnapshotPresent(%q) = %v, want %v", dataDir, got, tc.want)
			}
		})
	}
}
