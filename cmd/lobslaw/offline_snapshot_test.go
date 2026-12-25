package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/policy"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// withSnapshot plants a completed raft snapshot — a subdirectory of
// snapshots/ carrying a meta.json, the shape hashicorp's file snapshot
// store leaves behind — beside the store's state.db. On the next start
// raft restores that snapshot over the whole database, so any write
// made offline since it was taken is undone.
func withSnapshot(t *testing.T, ts *testStore) {
	t.Helper()
	snap := filepath.Join(filepath.Dir(ts.path), "snapshots", "1-2-3")
	if err := os.MkdirAll(snap, 0o755); err != nil {
		t.Fatalf("mkdir snapshot: %v", err)
	}
	if err := os.WriteFile(filepath.Join(snap, "meta.json"), []byte("{}"), 0o600); err != nil {
		t.Fatalf("write meta.json: %v", err)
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
