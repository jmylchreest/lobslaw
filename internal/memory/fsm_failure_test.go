package memory

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/archive"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestUnsupportedEntryStopsRaft(t *testing.T) {
	node, fsm := newTestRaft(t)
	// Inject committed input below proposal admission to test replay safety.
	data := mustMarshalEntry(t, &lobslawv1.LogEntry{Op: lobslawv1.LogOp(999)})
	response, err := node.applyRaw(data, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if failure, ok := response.(error); !ok || !errors.Is(failure, ErrFSMUnsupported) {
		t.Fatalf("response: %v", response)
	}
	select {
	case <-fsm.Failed():
	case <-time.After(5 * time.Second):
		t.Fatal("no failure signal")
	}
	deadline := time.After(5 * time.Second)
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for node.Raft.State() != raft.Shutdown {
		select {
		case <-deadline:
			t.Fatal("Raft did not stop")
		case <-ticker.C:
		}
	}
}

type failureSnapshotSink struct {
	bytes.Buffer
	cancelled bool
	closed    bool
}

func (s *failureSnapshotSink) ID() string    { return "test" }
func (s *failureSnapshotSink) Cancel() error { s.cancelled = true; return nil }
func (s *failureSnapshotSink) Close() error  { s.closed = true; return nil }

func TestPendingSnapshotCannotPublishAfterFSMFailure(t *testing.T) {
	fsm := NewFSM(replayStore(t))
	snap, err := fsm.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Release()
	fsm.Apply(&raft.Log{Index: 2, Data: []byte{0xff}})
	sink := &failureSnapshotSink{}
	if err := snap.Persist(sink); !errors.Is(err, ErrFSMUnsupported) {
		t.Fatalf("persist: %v", err)
	}
	if !sink.cancelled || sink.closed || sink.Len() != 0 {
		t.Fatal("failed snapshot published")
	}
}

func TestUnsupportedEntryRemainsReplayableAfterRestart(t *testing.T) {
	store := replayStore(t)
	unsupported := &raft.Log{Index: 7, Data: mustMarshalEntry(t, &lobslawv1.LogEntry{Op: lobslawv1.LogOp(999)})}
	NewFSM(store).Apply(unsupported)
	restarted := NewFSM(store)
	if err, ok := restarted.Apply(unsupported).(error); !ok || !errors.Is(err, ErrFSMUnsupported) {
		t.Fatalf("incompatible restart skipped entry: %v", err)
	}
	// Model a supported decoder after upgrade by supplying a understood entry
	// at the same log index. Production never edits the persisted log bytes.
	upgraded := NewFSM(store)
	valid := mustMarshalEntry(t, &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_PUT, Id: "recovered", Payload: &lobslawv1.LogEntry_Commitment{Commitment: &lobslawv1.AgentCommitment{Id: "recovered"}}})
	if err, ok := upgraded.Apply(&raft.Log{Index: 7, Data: valid}).(error); ok && err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(BucketCommitments, "recovered"); err != nil {
		t.Fatal(err)
	}
}

func TestKnownEntryOptionalFieldsAndCASConflictStillAdvance(t *testing.T) {
	fsm := NewFSM(replayStore(t))
	valid := mustMarshalEntry(t, &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_PUT, Id: "c", Payload: &lobslawv1.LogEntry_Commitment{Commitment: &lobslawv1.AgentCommitment{Id: "c"}}})
	valid = protowire.AppendTag(valid, 999, protowire.VarintType)
	valid = protowire.AppendVarint(valid, 1)
	if err, ok := fsm.Apply(&raft.Log{Index: 1, Data: valid}).(error); ok && err != nil {
		t.Fatal(err)
	}
	wrongRevision := uint64(999)
	claim := mustMarshalEntry(t, &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_CLAIM, Id: "c", ExpectedRevision: &wrongRevision, Payload: &lobslawv1.LogEntry_Commitment{Commitment: &lobslawv1.AgentCommitment{Id: "c"}}})
	if err, ok := fsm.Apply(&raft.Log{Index: 2, Data: claim}).(error); !ok || !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("claim: %v", err)
	}
	if fsm.lastApplied() != 2 || fsm.Failure() != nil {
		t.Fatalf("CAS rejection halted progress: index=%d failure=%v", fsm.lastApplied(), fsm.Failure())
	}
	if err, ok := fsm.Apply(&raft.Log{Index: 3, Data: valid}).(error); ok && err != nil {
		t.Fatal(err)
	}
	if fsm.lastApplied() != 3 {
		t.Fatal("valid entry after conflict skipped")
	}
}

// The failure can arrive after Persist's initial check, while bytes are copied.
type failingDuringCopySink struct {
	failureSnapshotSink
	fail func()
}

func (s *failingDuringCopySink) Write(data []byte) (int, error) {
	if s.fail != nil {
		fail := s.fail
		s.fail = nil
		fail()
	}
	return s.Buffer.Write(data)
}
func TestSnapshotCopyCannotPublishAfterFSMFailure(t *testing.T) {
	fsm := NewFSM(replayStore(t))
	snap, err := fsm.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Release()
	sink := &failingDuringCopySink{fail: func() { fsm.Apply(&raft.Log{Index: 2, Data: []byte{0xff}}) }}
	if err := snap.Persist(sink); !errors.Is(err, ErrFSMUnsupported) {
		t.Fatalf("persist: %v", err)
	}
	if !sink.cancelled || sink.closed {
		t.Fatal("snapshot published after failure during copy")
	}
}

// #471: an entry that cannot be stored halts the FSM without advancing, so it applies again once storage is fixed.
func TestStorageFailureHaltsWithoutAdvancing(t *testing.T) {
	store := replayStore(t)
	put := func(id string) []byte {
		return mustMarshalEntry(t, &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_PUT, Id: id, Payload: &lobslawv1.LogEntry_Commitment{Commitment: &lobslawv1.AgentCommitment{Id: id}}})
	}
	fsm := NewFSM(store)
	if err, ok := fsm.Apply(&raft.Log{Index: 1, Data: put("first")}).(error); ok && err != nil {
		t.Fatal(err)
	}
	full := failDisk(t, store)
	big := put("second")
	if err, ok := fsm.Apply(&raft.Log{Index: 2, Data: big}).(error); !ok || !errors.Is(err, ErrStorage) {
		t.Fatalf("apply on failed storage = %v; want ErrStorage", err)
	}
	if fsm.Failure() == nil {
		t.Fatal("a storage failure did not halt the FSM")
	}

	if err := full.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(store.path, store.key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	restarted := NewFSM(reopened)
	if got := restarted.lastApplied(); got != 1 {
		t.Fatalf("lastApplied after the failure = %d; want 1, so entry 2 is not skipped", got)
	}
	if err, ok := restarted.Apply(&raft.Log{Index: 2, Data: big}).(error); ok && err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Get(BucketCommitments, "second"); err != nil {
		t.Fatalf("entry 2 was skipped after restart: %v", err)
	}
}

// storedLastApplied reads the durable checkpoint, not the in-memory cache.
func storedLastApplied(t *testing.T, s *Store) uint64 {
	t.Helper()
	raw, err := s.Get(BucketRaftMeta, KeyLastAppliedIndex)
	if errors.Is(err, types.ErrNotFound) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return binary.BigEndian.Uint64(raw)
}

// #508 review: a write and its applied index commit together, so a restart cannot replay it and bump the revision twice.
func TestAppliedIndexCommitsWithTheMutation(t *testing.T) {
	store := replayStore(t)
	fsm := NewFSM(store)
	put := mustMarshalEntry(t, &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_PUT, Id: "c", Payload: &lobslawv1.LogEntry_Commitment{Commitment: &lobslawv1.AgentCommitment{Id: "c"}}})
	before := storeTransactionID(t, store)
	if err, ok := fsm.Apply(&raft.Log{Index: 1, Data: put}).(error); ok && err != nil {
		t.Fatal(err)
	}
	if commits := storeTransactionID(t, store) - before; commits != 1 {
		t.Fatalf("PUT committed %d transactions; want the record and the applied index in one", commits)
	}
	if got := storedLastApplied(t, store); got != 1 {
		t.Fatalf("stored applied index = %d, want 1", got)
	}
	wrongRevision := uint64(999)
	claim := mustMarshalEntry(t, &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_CLAIM, Id: "c", ExpectedRevision: &wrongRevision, Payload: &lobslawv1.LogEntry_Commitment{Commitment: &lobslawv1.AgentCommitment{Id: "c"}}})
	if err, ok := fsm.Apply(&raft.Log{Index: 2, Data: claim}).(error); !ok || !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("claim: %v", err)
	}
	if got := storedLastApplied(t, store); got != 2 {
		t.Fatalf("a rejected entry did not advance the stored index: %d", got)
	}

	restarted := NewFSM(store)
	before = storeTransactionID(t, store)
	for i, data := range [][]byte{put, claim} {
		restarted.Apply(&raft.Log{Index: uint64(i + 1), Data: data})
	}
	if commits := storeTransactionID(t, store) - before; commits != 0 {
		t.Fatalf("replay after restart committed %d transactions, want 0", commits)
	}
	raw, err := store.Get(BucketCommitments, "c")
	if err != nil {
		t.Fatal(err)
	}
	var c lobslawv1.AgentCommitment
	if err := proto.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	if c.GetRevision() != 1 {
		t.Fatalf("revision after replay = %d, want 1", c.GetRevision())
	}
}

// #508 review: a record this node cannot decrypt halts a claim instead of deciding it as missing on this replica alone.
func TestUnreadableRecordHaltsAClaimWithoutAdvancing(t *testing.T) {
	store := replayStore(t)
	fsm := NewFSM(store)
	put := mustMarshalEntry(t, &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_PUT, Id: "c", Payload: &lobslawv1.LogEntry_Commitment{Commitment: &lobslawv1.AgentCommitment{Id: "c"}}})
	if err, ok := fsm.Apply(&raft.Log{Index: 1, Data: put}).(error); ok && err != nil {
		t.Fatal(err)
	}
	corruptBucket(t, store, BucketCommitments)
	expected := uint64(1)
	claim := mustMarshalEntry(t, &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_CLAIM, Id: "c", ExpectedRevision: &expected, Payload: &lobslawv1.LogEntry_Commitment{Commitment: &lobslawv1.AgentCommitment{Id: "c"}}})
	err, _ := fsm.Apply(&raft.Log{Index: 2, Data: claim}).(error)
	requireStorageHalt(t, fsm, 1, err)
}

// corruptBucket overwrites every value in bucket, or adds one if it is empty, with bytes that will not decrypt.
func corruptBucket(t *testing.T, store *Store, bucket string) {
	t.Helper()
	if err := store.loadDB().Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists([]byte(bucket))
		if err != nil {
			return err
		}
		var keys [][]byte
		if err := b.ForEach(func(k, _ []byte) error { keys = append(keys, bytes.Clone(k)); return nil }); err != nil {
			return err
		}
		if len(keys) == 0 {
			keys = [][]byte{[]byte("unreadable")}
		}
		for _, k := range keys {
			if err := b.Put(k, []byte("not a sealed value")); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// requireStorageHalt checks an apply over unreadable data halted with ErrStorage and left the stored index at want.
func requireStorageHalt(t *testing.T, fsm *FSM, want uint64, err error) {
	t.Helper()
	if !errors.Is(err, ErrStorage) {
		t.Fatalf("apply over unreadable data = %v; want ErrStorage", err)
	}
	if fsm.Failure() == nil {
		t.Fatal("unreadable data did not halt the FSM")
	}
	if got := storedLastApplied(t, fsm.store); got != want {
		t.Fatalf("stored applied index = %d; want %d, so the entry applies again after repair", got, want)
	}
}

// #508 review: each apply that scans stored records halts on one it cannot decrypt instead of skipping the entry.
func TestUnreadableRecordsInApplyScansHalt(t *testing.T) {
	t.Run("sharing snapshot", func(t *testing.T) {
		node, fsm := newTestRaft(t)
		s := NewSharingStore(node, fsm.Store())
		p, err := s.PlanInstall(sharingFixture(t), "user:alice", map[string]string{"city": "London"})
		if err != nil {
			t.Fatal(err)
		}
		before := storedLastApplied(t, fsm.Store())
		corruptBucket(t, fsm.Store(), BucketSkills)
		requireStorageHalt(t, fsm, before, s.Apply(t.Context(), p, p.Digest))
	})
	t.Run("task admission capacity", func(t *testing.T) {
		node, fsm := newTestRaft(t)
		ctx := t.Context()
		if _, err := NewBotService(node, fsm.store).Put(ctx, &lobslawv1.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
			t.Fatal(err)
		}
		tasks, err := NewTaskApprovalStore(node, fsm.store)
		if err != nil {
			t.Fatal(err)
		}
		create := func() error {
			_, err := tasks.CreateTaskApproval(ctx, &lobslawv1.CreateTaskApprovalRequest{Owner: "user:alice", Actor: "bot:worker", InboxMaxPending: 5, Inbox: &lobslawv1.BotInboxItem{Recipient: "worker", Body: "work"}})
			return err
		}
		if err := create(); err != nil {
			t.Fatal(err)
		}
		before := storedLastApplied(t, fsm.store)
		corruptBucket(t, fsm.store, BucketBotInbox)
		requireStorageHalt(t, fsm, before, create())
	})
	t.Run("archive replacement", func(t *testing.T) {
		node, fsm := newTestRaft(t)
		ctx := t.Context()
		old := []archive.Record{archiveTestRecord(t, "sessions", "chat", &lobslawv1.SessionRecord{Id: "chat", FirstSeq: 1, NextSeq: 1})}
		if _, err := ApplyArchiveImport(ctx, node, fsm.Store(), old, ArchiveImportOptions{}, nil); err != nil {
			t.Fatal(err)
		}
		digest, err := ArchiveStateDigest(mustArchiveRecords(t, fsm.Store()))
		if err != nil {
			t.Fatal(err)
		}
		incoming := []archive.Record{archiveTestRecord(t, "sessions", "chat", &lobslawv1.SessionRecord{Id: "chat", FirstSeq: 5, NextSeq: 5})}
		opts := ArchiveImportOptions{SourceID: "local", BackupDigest: digest, Replace: []ArchiveRecordRef{{Kind: "sessions", ID: "chat"}}}
		before := storedLastApplied(t, fsm.Store())
		// Corrupt between the leader's checks and the apply, so only the apply-time scan sees it.
		corrupting := applyFunc(func(data []byte, timeout time.Duration) (any, error) {
			corruptBucket(t, fsm.Store(), BucketSessions)
			return node.Apply(data, timeout)
		})
		_, err = ApplyArchiveImport(ctx, corrupting, fsm.Store(), incoming, opts, nil)
		requireStorageHalt(t, fsm, before, err)
	})
}

type applyFunc func([]byte, time.Duration) (any, error)

func (f applyFunc) Apply(data []byte, timeout time.Duration) (any, error) { return f(data, timeout) }

func (f applyFunc) ApplyOrForward(_ context.Context, data []byte, timeout time.Duration) (any, error) {
	return f(data, timeout)
}

// #508 review: a restart over an unreadable or malformed applied index halts instead of replaying from zero.
func TestDamagedAppliedIndexHaltsBeforeReplay(t *testing.T) {
	for name, damage := range map[string]func(*testing.T, *Store){
		"malformed": func(t *testing.T, s *Store) {
			if err := s.Put(BucketRaftMeta, KeyLastAppliedIndex, []byte{0, 0, 1}); err != nil {
				t.Fatal(err)
			}
		},
		"unreadable": func(t *testing.T, s *Store) { corruptBucket(t, s, BucketRaftMeta) },
	} {
		t.Run(name, func(t *testing.T) {
			store := replayStore(t)
			put := mustMarshalEntry(t, &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_PUT, Id: "c", Payload: &lobslawv1.LogEntry_Commitment{Commitment: &lobslawv1.AgentCommitment{Id: "c"}}})
			if err, ok := NewFSM(store).Apply(&raft.Log{Index: 1, Data: put}).(error); ok && err != nil {
				t.Fatal(err)
			}
			damage(t, store)
			restarted := NewFSM(store)
			before := storeTransactionID(t, store)
			err, _ := restarted.Apply(&raft.Log{Index: 1, Data: put}).(error)
			if !errors.Is(err, ErrStorage) || restarted.Failure() == nil {
				t.Fatalf("replay over a damaged index = %v; want an ErrStorage halt", err)
			}
			if commits := storeTransactionID(t, store) - before; commits != 0 {
				t.Fatalf("replay over a damaged index committed %d transactions", commits)
			}
		})
	}
}

// failDisk reopens the store over a read-only file: reads work but every commit fails, as on a full or failed disk.
func failDisk(t *testing.T, store *Store) *bolt.DB {
	t.Helper()
	if err := store.loadDB().Close(); err != nil {
		t.Fatal(err)
	}
	full, err := bolt.Open(store.path, 0o600, &bolt.Options{OpenFile: func(name string, _ int, perm os.FileMode) (*os.File, error) {
		return os.OpenFile(name, os.O_RDONLY, perm)
	}})
	if err != nil {
		t.Fatal(err)
	}
	store.db.Store(full)
	return full
}

// Codex pre-review on #508: an entry that writes nothing still halts when the disk refuses its checkpoint.
func TestRefusedCheckpointForANoWriteEntryHalts(t *testing.T) {
	store := replayStore(t)
	fsm := NewFSM(store)
	put := mustMarshalEntry(t, &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_PUT, Id: "c", Payload: &lobslawv1.LogEntry_Commitment{Commitment: &lobslawv1.AgentCommitment{Id: "c"}}})
	if err, ok := fsm.Apply(&raft.Log{Index: 1, Data: put}).(error); ok && err != nil {
		t.Fatal(err)
	}
	full := failDisk(t, store)
	defer func() { _ = full.Close() }()
	wrongRevision := uint64(999)
	claim := mustMarshalEntry(t, &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_CLAIM, Id: "c", ExpectedRevision: &wrongRevision, Payload: &lobslawv1.LogEntry_Commitment{Commitment: &lobslawv1.AgentCommitment{Id: "c"}}})
	err, _ := fsm.Apply(&raft.Log{Index: 2, Data: claim}).(error)
	if !errors.Is(err, ErrStorage) || fsm.Failure() == nil {
		t.Fatalf("rejected claim on a refusing disk = %v, failure %v; want an ErrStorage halt", err, fsm.Failure())
	}
	if got := storedLastApplied(t, store); got != 1 {
		t.Fatalf("stored applied index = %d, want 1", got)
	}
}
