package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/raft"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/policy"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// withSnapshot leaves a real completed snapshot beside the store's
// state.db, laid down by the raft library itself exactly as NewRaft's
// store does — the layout hashicorp's file snapshot store writes, nested
// one "snapshots" directory below the base. On the next start raft
// restores that snapshot over the whole database, so any write made
// offline since it was taken is undone.
func withSnapshot(t *testing.T, ts *testStore) {
	t.Helper()
	base := filepath.Join(filepath.Dir(ts.path), memory.SnapshotDir)
	store, err := raft.NewFileSnapshotStore(base, 1, io.Discard)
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
}

// TestOfflineForgetRefusedWithSnapshot is the reproduction for #373:
// an offline --apply write survives only while the node has no raft
// snapshot, because the next start restores the snapshot over the whole
// of state.db. With a snapshot present the write must be refused, not
// silently undone at the next start.
func TestOfflineForgetRefusedWithSnapshot(t *testing.T) {
	ts := newTestStore(t)
	seedCascade(t, ts)
	withSnapshot(t, ts)

	err := memoryForget(ts.flags("--id", "src-1", "--apply"))
	if !errors.Is(err, errOfflineSnapshot) {
		t.Fatalf("memory forget --apply with a raft snapshot: got %v, want errOfflineSnapshot refusal", err)
	}

	ts.with(t, func(store *memory.Store) {
		if rec := mustLoad(t, store, "src-1"); rec == nil {
			t.Error("src-1 was deleted despite the refusal")
		}
	})
}

// TestOfflineForgetRefusedThroughSymlinkedStateDB: a symlinked --state-db must not dodge the guard.
func TestOfflineForgetRefusedThroughSymlinkedStateDB(t *testing.T) {
	ts := newTestStore(t)
	seedCascade(t, ts)
	withSnapshot(t, ts)

	linkDir := t.TempDir()
	linkPath := filepath.Join(linkDir, "state.db")
	if err := os.Symlink(ts.path, linkPath); err != nil {
		t.Fatalf("symlink state.db: %v", err)
	}

	err := memoryForget([]string{"--state-db", linkPath, "--memory-key-ref", "env:TEST_MEMORY_KEY", "--id", "src-1", "--apply"})
	if !errors.Is(err, errOfflineSnapshot) {
		t.Fatalf("memory forget --apply through a symlinked state.db with a raft snapshot: got %v, want errOfflineSnapshot refusal", err)
	}

	ts.with(t, func(store *memory.Store) {
		if rec := mustLoad(t, store, "src-1"); rec == nil {
			t.Error("src-1 was deleted despite the refusal")
		}
	})
}

// A hard link hides the snapshot repository, so refusal must protect the original database.
func TestOfflineForgetRefusedThroughHardLinkedStateDB(t *testing.T) {
	ts := newTestStore(t)
	seedCascade(t, ts)
	withSnapshot(t, ts)

	linkPath := filepath.Join(t.TempDir(), "state.db")
	if err := os.Link(ts.path, linkPath); err != nil {
		t.Fatalf("hard link state.db: %v", err)
	}

	err := memoryForget([]string{"--state-db", linkPath, "--memory-key-ref", "env:TEST_MEMORY_KEY", "--id", "src-1", "--apply"})
	if !errors.Is(err, errOfflineHardLink) {
		t.Errorf("memory forget --apply through a hard-linked state.db: got %v, want errOfflineHardLink refusal", err)
	}

	ts.with(t, func(store *memory.Store) {
		if rec := mustLoad(t, store, "src-1"); rec == nil {
			t.Error("src-1 was deleted from the original database despite the refusal")
		}
	})

	// A known snapshot must retain its specific recovery advice even when hard links exist.
	if err := memoryForget(ts.flags("--id", "src-1", "--apply")); !errors.Is(err, errOfflineSnapshot) {
		t.Errorf("memory forget --apply at the original path: got %v, want errOfflineSnapshot refusal", err)
	}
}

// Dry runs through a hard link remain available because they cannot undo the original data.
func TestOfflineForgetDryRunAllowedThroughHardLinkedStateDB(t *testing.T) {
	ts := newTestStore(t)
	seedCascade(t, ts)
	withSnapshot(t, ts)

	linkPath := filepath.Join(t.TempDir(), "state.db")
	if err := os.Link(ts.path, linkPath); err != nil {
		t.Fatalf("hard link state.db: %v", err)
	}

	if err := memoryForget([]string{"--state-db", linkPath, "--memory-key-ref", "env:TEST_MEMORY_KEY", "--id", "src-1"}); err != nil {
		t.Fatalf("dry run through a hard-linked state.db: %v", err)
	}

	ts.with(t, func(store *memory.Store) {
		if rec := mustLoad(t, store, "src-1"); rec == nil {
			t.Error("src-1 was deleted from the original database by a dry run")
		}
	})
}

// Even without a snapshot, a hard link cannot establish which directory owns the database.
func TestOfflineForgetRefusedThroughHardLinkedStateDBWithoutSnapshot(t *testing.T) {
	ts := newTestStore(t)
	seedCascade(t, ts)

	linkPath := filepath.Join(t.TempDir(), "state.db")
	if err := os.Link(ts.path, linkPath); err != nil {
		t.Fatalf("hard link state.db: %v", err)
	}

	err := memoryForget([]string{"--state-db", linkPath, "--memory-key-ref", "env:TEST_MEMORY_KEY", "--id", "src-1", "--apply"})
	if !errors.Is(err, errOfflineHardLink) {
		t.Errorf("memory forget --apply through a hard link without a snapshot: got %v, want errOfflineHardLink refusal", err)
	}

	ts.with(t, func(store *memory.Store) {
		if rec := mustLoad(t, store, "src-1"); rec == nil {
			t.Error("src-1 was deleted from the original database despite the refusal")
		}
	})
}

// TestOfflineForgetDryRunAllowedWithSnapshot: a dry run writes nothing,
// so a snapshot must not block it.
func TestOfflineForgetDryRunAllowedWithSnapshot(t *testing.T) {
	ts := newTestStore(t)
	seedCascade(t, ts)
	withSnapshot(t, ts)

	if err := memoryForget(ts.flags("--id", "src-1")); err != nil {
		t.Fatalf("dry run with a snapshot present: %v", err)
	}

	ts.with(t, func(store *memory.Store) {
		if rec := mustLoad(t, store, "src-1"); rec == nil {
			t.Error("src-1 was deleted by a dry run")
		}
	})
}

// TestOfflineForgetApplyWithoutSnapshotWrites: with no snapshot the
// direct write is the recourse it exists to provide, so it still goes
// through.
func TestOfflineForgetApplyWithoutSnapshotWrites(t *testing.T) {
	ts := newTestStore(t)
	seedCascade(t, ts)

	if err := memoryForget(ts.flags("--id", "src-1", "--apply")); err != nil {
		t.Fatalf("memory forget --apply without a snapshot: %v", err)
	}

	ts.with(t, func(store *memory.Store) {
		if rec := mustLoad(t, store, "src-1"); rec != nil {
			t.Error("src-1 survived; the write should have gone through")
		}
	})
}

// TestOfflineWritersRefuseWithSnapshot covers the offline writers other
// than memory forget: each must refuse --apply on a node with a raft
// snapshot rather than write into a state.db the next start replaces.
func TestOfflineWritersRefuseWithSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(args []string) error
		args []string
	}{
		{"learned discard", learnedDiscard, []string{"--apply"}},
		{"policy revoke-approvals", policyRevokeApprovals, []string{"--apply"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := newTestStore(t)
			seedApprovalRule(t, ts, "rule-1")
			withSnapshot(t, ts)
			if err := tc.run(ts.flags(tc.args...)); !errors.Is(err, errOfflineSnapshot) {
				t.Fatalf("%s --apply with a raft snapshot: got %v, want errOfflineSnapshot refusal", tc.name, err)
			}
		})
	}
}

// TestOfflineRefusalAdviceNamesARealRecovery: a refusal is only useful
// when the recovery it points at exists. Every offline writer except
// learned discard has a live counterpart, so "run it against the running
// node" is a real instruction for them; discard has no live form, so its
// refusal names the archive command that does.
func TestOfflineRefusalAdviceNamesARealRecovery(t *testing.T) {
	ts := newTestStore(t)
	seedCascade(t, ts)
	withSnapshot(t, ts)

	err := learnedDiscard(ts.flags("--apply"))
	if !errors.Is(err, errOfflineSnapshot) {
		t.Fatalf("learned discard --apply with a raft snapshot: got %v, want errOfflineSnapshot refusal", err)
	}
	if !strings.Contains(err.Error(), "lobslaw learned archive <id> <reason>") {
		t.Errorf("discard refusal does not name a command that exists: %v", err)
	}
	if strings.Contains(err.Error(), "run the command against the running node") {
		t.Errorf("discard refusal points at a live form that does not exist: %v", err)
	}

	err = memoryForget(ts.flags("--id", "src-1", "--apply"))
	if !errors.Is(err, errOfflineSnapshot) {
		t.Fatalf("memory forget --apply with a raft snapshot: got %v, want errOfflineSnapshot refusal", err)
	}
	if !strings.Contains(err.Error(), "run the command against the running node") {
		t.Errorf("memory forget refusal lost the running-node advice: %v", err)
	}
}

// seedApprovalRule stores a rule minted by an approval, the only kind
// revoke-approvals acts on.
func seedApprovalRule(t *testing.T, ts *testStore, id string) {
	t.Helper()
	raw, err := proto.Marshal(&lobslawv1.PolicyRule{Id: id, CreatedBy: policy.ApprovalRulePrefix + "test"})
	if err != nil {
		t.Fatalf("marshal rule: %v", err)
	}
	ts.with(t, func(store *memory.Store) {
		if err := store.Put(memory.BucketPolicyRules, id, raw); err != nil {
			t.Fatalf("seed rule: %v", err)
		}
	})
}
