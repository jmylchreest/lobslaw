package memory

import (
	"os"
	"path/filepath"
	"testing"
)

// TestRaftSnapshotPresent covers the check the offline writers use to
// refuse a write the node's next start would undo: a completed snapshot
// (a directory under snapshots/ carrying meta.json) means yes, a
// missing directory means no, and an in-progress *.tmp install means
// neither until it finishes.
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
			name: "empty snapshots directory",
			arrange: func(t *testing.T, dataDir string) {
				if err := os.MkdirAll(filepath.Join(dataDir, SnapshotDir), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			want: false,
		},
		{
			name: "in-progress install does not count",
			arrange: func(t *testing.T, dataDir string) {
				tmp := filepath.Join(dataDir, SnapshotDir, "4-5-6.tmp")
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
				snap := filepath.Join(dataDir, SnapshotDir, "4-5-6")
				if err := os.MkdirAll(snap, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(snap, "meta.json"), []byte("{}"), 0o600); err != nil {
					t.Fatal(err)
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
