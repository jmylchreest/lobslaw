package memory

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func newContractOutboxStore(t *testing.T, active uint32) *Store {
	t.Helper()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(filepath.Join(t.TempDir(), "state.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if active > 1 {
		if err := s.loadDB().Update(func(tx *bolt.Tx) error { return activateContract(tx, active, s.cipher) }); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func snapshotOutboxTest(t *testing.T, s *Store) []byte {
	t.Helper()
	snap, err := NewFSM(s).Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Release()
	sink := &failureSnapshotSink{}
	if err := snap.Persist(sink); err != nil {
		t.Fatal(err)
	}
	return bytes.Clone(sink.Bytes())
}

func TestEmbeddingOutboxDormantUntilActivation(t *testing.T) {
	svc := newTestServiceStack(t)
	for _, active := range []uint32{1, 2} {
		t.Run(fmt.Sprint(active), func(t *testing.T) {
			if active == 2 {
				activateOutboxServiceContract(t, svc, 2)
			}
			id := fmt.Sprintf("legacy-%d", active)
			if _, err := Remember(ownedCtx(), svc.raft, nil, 0, &pb.EpisodicRecord{Id: id, Event: "Leeds", Retention: pb.Retention_RETENTION_LONG_TERM}); err != nil {
				t.Fatal(err)
			}
			if _, err := Remember(ownedCtx(), svc.raft, fixedEmbedder{}, 0, &pb.EpisodicRecord{Id: "covered-" + id, Event: "York", Retention: pb.Retention_RETENTION_LONG_TERM}); err != nil {
				t.Fatal(err)
			}
			requireOutboxStats(t, svc.store, 0, 0)
			before := snapshotOutboxTest(t, svc.store)
			svc.SetEmbedder(fixedEmbedder{})
			d := svc.DreamRunner()
			if err := d.backfillEmbeddings(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := d.drainEmbeddings(t.Context(), time.Now()); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, snapshotOutboxTest(t, svc.store)) {
				t.Fatal("dormant outbox changed snapshot bytes")
			}
			if err := svc.store.loadDB().View(func(tx *bolt.Tx) error {
				if tx.Bucket([]byte(BucketEmbedOutbox)) != nil || tx.Bucket([]byte(BucketRaftMeta)).Get([]byte(embedOutboxBackfillKey)) != nil {
					t.Fatal("inactive contract contains outbox state")
				}
				_, err := validateStateFormat(tx, svc.store.cipher, true)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			copyStore, err := OpenStore(filepath.Join(t.TempDir(), "state.db"), svc.store.key)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = copyStore.Close() }()
			if err := NewFSM(copyStore).Restore(io.NopCloser(bytes.NewReader(before))); err != nil {
				t.Fatal(err)
			}
			state, err := copyStore.ContractState()
			if err != nil || state.Active != active {
				t.Fatalf("snapshot changed contract: %+v %v", state, err)
			}
		})
	}
	activateOutboxServiceContract(t, svc, 3)
	requireOutboxStats(t, svc.store, 2, 0)
	for _, id := range []string{"legacy-1", "legacy-2"} {
		if got := readOutbox(t, svc.store, id); got.Attempts != 0 || got.Failed {
			t.Fatal(got)
		}
	}
	if _, err := svc.store.Get(BucketRaftMeta, embedOutboxBackfillKey); err != nil {
		t.Fatal("activation did not commit backfill marker", err)
	}
	if err := svc.DreamRunner().drainEmbeddings(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	requireOutboxStats(t, svc.store, 0, 0)
	result, err := svc.Search(ownedCtx(), &pb.SearchRequest{Embedding: []float32{0.1, 0.2}})
	if err != nil || len(result.GetHits()) != 4 {
		t.Fatalf("activation did not recover legacy memories: %v %v", result, err)
	}
}

func TestEmbeddingOutboxProposalAndApplyGates(t *testing.T) {
	svc := newTestServiceStack(t)
	entry := &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_EmbedOutboxUpdate{EmbedOutboxUpdate: &pb.EmbedOutboxUpdate{Backfill: true}}}
	raw, err := proto.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	for _, active := range []uint32{1, 2} {
		if active == 2 {
			activateOutboxServiceContract(t, svc, 2)
		}
		before := svc.raft.fsm.lastApplied()
		if _, err := svc.raft.Apply(raw, time.Second); err == nil || !strings.Contains(err.Error(), "contract 3") {
			t.Fatalf("contract %d accepted ordinary/forwarded raw outbox proposal: %v", active, err)
		}
		if svc.raft.fsm.lastApplied() != before || svc.raft.fsm.Failure() != nil {
			t.Fatal("refused proposal reached FSM")
		}
		store := newContractOutboxStore(t, active)
		fsm := NewFSM(store)
		if result := fsm.Apply(&raft.Log{Data: raw}); result == nil || fsm.Failure() == nil {
			t.Fatalf("replica ignored active contract %d", active)
		}
	}
	activateOutboxServiceContract(t, svc, 3)
	if result, err := svc.raft.Apply(raw, time.Second); err != nil || result != nil {
		t.Fatalf("active outbox refused: %v %v", result, err)
	}
}

func TestEmbeddingOutboxStateValidation(t *testing.T) {
	for _, active := range []uint32{1, 2} {
		for _, stateKind := range []string{"bucket", "marker"} {
			t.Run(fmt.Sprintf("%d/%s", active, stateKind), func(t *testing.T) {
				s := newContractOutboxStore(t, active)
				if err := s.loadDB().Update(func(tx *bolt.Tx) error {
					if stateKind == "bucket" {
						_, err := tx.CreateBucket([]byte(BucketEmbedOutbox))
						return err
					}
					return putArchiveValue(tx, s, BucketRaftMeta, embedOutboxBackfillKey, []byte{1})
				}); err != nil {
					t.Fatal(err)
				}
				if err := s.loadDB().View(func(tx *bolt.Tx) error { _, err := validateStateFormat(tx, s.cipher, true); return err }); err == nil {
					t.Fatal("accepted outbox state below contract 3")
				}
			})
		}
	}
}

func TestEmbeddingOutboxMigrationPreservesActiveContract(t *testing.T) {
	for _, fixture := range []struct{ version, active int }{{0, 1}, {0, 2}, {0, 3}, {1, 1}, {2, 2}, {3, 3}} {
		t.Run(fmt.Sprintf("%d/%d", fixture.version, fixture.active), func(t *testing.T) {
			s := newContractOutboxStore(t, uint32(fixture.active))
			if fixture.version == 0 {
				if err := s.loadDB().Update(func(tx *bolt.Tx) error { return tx.DeleteBucket([]byte(formatBucket)) }); err != nil {
					t.Fatal(err)
				}
			}
			if err := upgradeStateDB(s.loadDB(), s.cipher); err != nil {
				t.Fatal(err)
			}
			state, err := s.ContractState()
			if err != nil || state.Active != uint32(fixture.active) {
				t.Fatalf("migration advanced inactive outbox: %+v %v", state, err)
			}
			if err := s.loadDB().View(func(tx *bolt.Tx) error {
				if (tx.Bucket([]byte(BucketEmbedOutbox)) != nil) != (fixture.active == 3) {
					t.Fatal("wrong outbox bucket set")
				}
				_, err := validateStateFormat(tx, s.cipher, true)
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

type failingVectorApplier struct{ captureApplier }

func (a *failingVectorApplier) ApplyOrForward(ctx context.Context, raw []byte, timeout time.Duration) (any, error) {
	result, err := a.captureApplier.ApplyOrForward(ctx, raw, timeout)
	if err == nil && a.entries[len(a.entries)-1].GetVectorRecord() != nil {
		return nil, errors.New("vector unavailable")
	}
	return result, err
}

func TestRememberLegacyVectorFailureWarns(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	applier := &failingVectorApplier{}
	if _, err := Remember(ownedCtx(), applier, fixedEmbedder{}, 0, &pb.EpisodicRecord{Id: "legacy", Event: "Leeds"}); err != nil {
		t.Fatal("best-effort vector failure lost memory", err)
	}
	if len(applier.entries) != 2 || applier.entries[1].GetVectorRecord() == nil || !strings.Contains(logs.String(), "vector indexing failed") {
		t.Fatalf("legacy write or warning absent: %v %s", applier.entries, logs.String())
	}
}

func TestEmbeddingOutboxArchiveFollowsActiveContract(t *testing.T) {
	for _, active := range []uint32{1, 2, 3} {
		t.Run(fmt.Sprint(active), func(t *testing.T) {
			s := newContractOutboxStore(t, active)
			fsm := NewFSM(s)
			raw, err := proto.Marshal(&pb.EpisodicRecord{Id: "imported", Event: "Leeds", Owner: "user:alice"})
			if err != nil {
				t.Fatal(err)
			}
			for _, remove := range []bool{false, true} {
				entry := &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_ArchiveBatch{ArchiveBatch: &pb.ArchiveBatch{ImportId: "archive", BatchId: fmt.Sprint(remove), Receipt: []byte{1}, Records: []*pb.ArchiveMutation{{Kind: "episodic", Id: "imported", Payload: raw, Delete: remove}}}}}
				if remove {
					digest, err := ArchiveStateDigest(mustArchiveRecords(t, s))
					if err != nil {
						t.Fatal(err)
					}
					entry.GetArchiveBatch().BackupDigest = digest
				}
				if result := applyEntry(t, fsm, entry); result != nil {
					t.Fatal(result)
				}
				depth := 0
				if active == 3 && !remove {
					depth = 1
				}
				requireOutboxStats(t, s, depth, 0)
			}
		})
	}
}

func TestEmbeddingOutboxActivationBackfillRollsBack(t *testing.T) {
	s := newContractOutboxStore(t, 2)
	prepare := &pb.UpgradeCommand{Action: "prepare", TransitionId: "outbox", Target: 3, MembershipIndex: 1, MemberIds: []string{"solo"}}
	if err := s.applyUpgrade(prepare, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(BucketVectorRecords, "corrupt", []byte{0xff}); err != nil {
		t.Fatal(err)
	}
	before := snapshotOutboxTest(t, s)
	finalize := proto.Clone(prepare).(*pb.UpgradeCommand)
	finalize.Action = "finalize"
	if err := s.applyUpgrade(finalize, 2); err == nil {
		t.Fatal("corrupt backfill source did not abort activation")
	}
	if !bytes.Equal(before, snapshotOutboxTest(t, s)) {
		t.Fatal("failed activation changed state bytes")
	}
	state, err := s.ContractState()
	if err != nil || state.Active != 2 || state.Prepared == nil {
		t.Fatalf("failed activation changed durable contract: %+v %v", state, err)
	}
}
