package memory

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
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
	// Reopen over a read-only file: reads work but every commit fails to write, as on a full or failed disk.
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
	if err := store.loadDB().Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(BucketCommitments)).Put([]byte("c"), []byte("not a sealed value"))
	}); err != nil {
		t.Fatal(err)
	}
	expected := uint64(1)
	claim := mustMarshalEntry(t, &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_CLAIM, Id: "c", ExpectedRevision: &expected, Payload: &lobslawv1.LogEntry_Commitment{Commitment: &lobslawv1.AgentCommitment{Id: "c"}}})
	if err, ok := fsm.Apply(&raft.Log{Index: 2, Data: claim}).(error); !ok || !errors.Is(err, ErrStorage) {
		t.Fatalf("claim over an unreadable record = %v; want ErrStorage", err)
	}
	if fsm.Failure() == nil {
		t.Fatal("an unreadable record did not halt the FSM")
	}
	if got := storedLastApplied(t, store); got != 1 {
		t.Fatalf("stored applied index = %d; want 1, so the claim applies again after repair", got)
	}
}
