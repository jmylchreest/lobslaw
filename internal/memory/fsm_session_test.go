package memory

import (
	"bytes"
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/hashicorp/raft"
	bolt "go.etcd.io/bbolt"
	bolterrors "go.etcd.io/bbolt/errors"
	"google.golang.org/protobuf/proto"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func storeTransactionID(t *testing.T, s *Store) int {
	t.Helper()
	var id int
	if err := s.loadDB().View(func(tx *bolt.Tx) error {
		id = tx.ID()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func sessionBucketValues(t *testing.T, s *Store) map[string][]byte {
	t.Helper()
	values := make(map[string][]byte)
	if err := s.loadDB().View(func(tx *bolt.Tx) error {
		for _, name := range []string{BucketSessions, BucketSessionMessages} {
			if err := tx.Bucket([]byte(name)).ForEach(func(k, v []byte) error {
				values[name+"/"+string(k)] = bytes.Clone(v)
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return values
}

func TestFSMApplySessionAppendBatch(t *testing.T) {
	t.Parallel()
	s, f := newClaimTestStore(t)
	id := "rest:1"
	initial := &lobslawv1.SessionAppendRecord{Session: &lobslawv1.SessionRecord{Id: id, NextSeq: 10, Summary: "earlier"}}
	for seq := range uint64(10) {
		initial.Messages = append(initial.Messages, &lobslawv1.SessionMessage{SessionId: id, Seq: seq, Content: "old"})
	}
	if err := f.applySessionAppend(initial); err != nil {
		t.Fatal(err)
	}
	rec := &lobslawv1.SessionAppendRecord{Session: &lobslawv1.SessionRecord{Id: id, FirstSeq: 5, NextSeq: 20, Summary: "earlier"}}
	for seq := range uint64(5) {
		rec.EvictKeys = append(rec.EvictKeys, sessionMessageKey(id, seq))
	}
	for seq := uint64(10); seq < 20; seq++ {
		rec.Messages = append(rec.Messages, &lobslawv1.SessionMessage{SessionId: id, Seq: seq, Content: "new"})
	}
	rec.Messages = append(rec.Messages, nil)
	for range 2 {
		before := storeTransactionID(t, s)
		if err := f.applySessionAppend(rec); err != nil {
			t.Fatal(err)
		}
		if commits := storeTransactionID(t, s) - before; commits != 1 {
			t.Errorf("append committed %d transactions, want 1", commits)
		}
		for seq := range uint64(20) {
			raw, err := s.Get(BucketSessionMessages, sessionMessageKey(id, seq))
			if seq < 5 {
				if !errors.Is(err, types.ErrNotFound) {
					t.Errorf("evicted message %d: got %v, want ErrNotFound", seq, err)
				}
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			want := initial.Messages[seq%10]
			if seq >= 10 {
				want = rec.Messages[seq-10]
			}
			var got lobslawv1.SessionMessage
			if err := proto.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			if !proto.Equal(&got, want) {
				t.Errorf("message %d = %v, want %v", seq, &got, want)
			}
		}
		raw, err := s.Get(BucketSessions, id)
		if err != nil {
			t.Fatal(err)
		}
		var got lobslawv1.SessionRecord
		if err := proto.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(&got, rec.Session) {
			t.Errorf("session = %v, want %v", &got, rec.Session)
		}
	}
}

func TestFSMApplySessionAppendBatchRollback(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"message marshal", "session marshal", "session put"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, f := newClaimTestStore(t)
			id := "rest:1"
			initial := &lobslawv1.SessionAppendRecord{Session: &lobslawv1.SessionRecord{Id: id, NextSeq: 1}, Messages: []*lobslawv1.SessionMessage{{SessionId: id, Content: "old"}}}
			if err := f.applySessionAppend(initial); err != nil {
				t.Fatal(err)
			}
			rec := &lobslawv1.SessionAppendRecord{Session: &lobslawv1.SessionRecord{Id: id, FirstSeq: 1, NextSeq: 3}, EvictKeys: []string{sessionMessageKey(id, 0)}, Messages: []*lobslawv1.SessionMessage{{SessionId: id, Seq: 1, Content: "new"}, {SessionId: id, Seq: 2, Content: "newer"}}}
			switch name {
			case "message marshal":
				rec.Messages[1].Content = string([]byte{0xff})
			case "session marshal":
				rec.Session.Title = string([]byte{0xff})
			case "session put":
				if err := s.loadDB().Update(func(tx *bolt.Tx) error {
					b := tx.Bucket([]byte(BucketSessions))
					if err := b.Delete([]byte(id)); err != nil {
						return err
					}
					_, err := b.CreateBucket([]byte(id))
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
			before := sessionBucketValues(t, s)
			if err := f.applySessionAppend(rec); err == nil {
				t.Fatal("append succeeded, want mid-batch failure")
			}
			if !maps.EqualFunc(before, sessionBucketValues(t, s), bytes.Equal) {
				t.Fatal("failed append changed session or messages")
			}
		})
	}
}

func TestFSMPurgeSessionBatch(t *testing.T) {
	t.Parallel()
	s, f := newClaimTestStore(t)
	for _, id := range []string{"rest:1", "rest:10"} {
		if err := s.Put(BucketSessions, id, []byte("index")); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.loadDB().Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(BucketSessionMessages))
		for seq := range uint64(200) {
			if err := b.Put([]byte(sessionMessageKey("rest:1", seq)), []byte("invalid ciphertext")); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(BucketSessionMessages, sessionMessageKey("rest:10", 0), []byte("neighbour")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		before := storeTransactionID(t, s)
		if err := f.purgeSession("rest:1"); err != nil {
			t.Fatal(err)
		}
		if commits := storeTransactionID(t, s) - before; commits != 1 {
			t.Errorf("purge committed %d transactions, want 1", commits)
		}
		remaining := sessionBucketValues(t, s)
		if len(remaining) != 2 {
			t.Errorf("remaining keys = %v, want only neighbouring session and message", slices.Sorted(maps.Keys(remaining)))
		}
		for bucket, key := range map[string]string{BucketSessions: "rest:10", BucketSessionMessages: sessionMessageKey("rest:10", 0)} {
			if _, err := s.Get(bucket, key); err != nil {
				t.Fatalf("neighbour %s/%s: %v", bucket, key, err)
			}
		}
	}
}

func TestFSMPurgeSessionBatchRollback(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"cursor delete", "session delete"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, f := newClaimTestStore(t)
			id := "rest:1"
			if err := s.Put(BucketSessions, id, []byte("index")); err != nil {
				t.Fatal(err)
			}
			for seq := range uint64(3) {
				if err := s.Put(BucketSessionMessages, sessionMessageKey(id, seq), []byte("keep")); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.loadDB().Update(func(tx *bolt.Tx) error {
				bucket, key := BucketSessionMessages, sessionMessageKey(id, 3)
				if name == "session delete" {
					bucket, key = BucketSessions, id
					if err := tx.Bucket([]byte(bucket)).Delete([]byte(key)); err != nil {
						return err
					}
				}
				_, err := tx.Bucket([]byte(bucket)).CreateBucket([]byte(key))
				return err
			}); err != nil {
				t.Fatal(err)
			}
			before := sessionBucketValues(t, s)
			if err := f.purgeSession(id); !errors.Is(err, bolterrors.ErrIncompatibleValue) {
				t.Fatalf("purge error = %v, want ErrIncompatibleValue", err)
			}
			if !maps.EqualFunc(before, sessionBucketValues(t, s), bytes.Equal) {
				t.Fatal("failed purge changed session or messages")
			}
		})
	}
}

func TestFSMSessionBatchReplay(t *testing.T) {
	t.Parallel()
	s, f := newClaimTestStore(t)
	id := "rest:1"
	entries := []*lobslawv1.LogEntry{
		{Op: lobslawv1.LogOp_LOG_OP_PUT, Payload: &lobslawv1.LogEntry_SessionAppend{SessionAppend: &lobslawv1.SessionAppendRecord{Session: &lobslawv1.SessionRecord{Id: id, NextSeq: 1}, Messages: []*lobslawv1.SessionMessage{{SessionId: id, Content: "hello"}}}}},
		{Op: lobslawv1.LogOp_LOG_OP_DELETE, Id: id, Payload: &lobslawv1.LogEntry_Session{Session: &lobslawv1.SessionRecord{Id: id}}},
	}
	logs := make([]*raft.Log, 0, len(entries))
	for i, entry := range entries {
		data, err := proto.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		log := &raft.Log{Index: uint64(i + 1), Data: data}
		logs = append(logs, log)
		before := storeTransactionID(t, s)
		if result := f.Apply(log); result != nil {
			t.Fatal(result)
		}
		if commits := storeTransactionID(t, s) - before; commits != 1 {
			t.Errorf("apply committed %d transactions, want the batch and its last-applied marker in one", commits)
		}
	}
	before := storeTransactionID(t, s)
	restarted := NewFSM(s)
	for _, log := range logs {
		if result := restarted.Apply(log); result != nil {
			t.Fatal(result)
		}
	}
	if commits := storeTransactionID(t, s) - before; commits != 0 {
		t.Errorf("replay committed %d transactions, want 0", commits)
	}
	if len(sessionBucketValues(t, s)) != 0 || restarted.lastApplied() != 2 {
		t.Fatal("replay resurrected purged session or changed last-applied index")
	}
}

func TestConditionalSessionAppendAcrossActivation(t *testing.T) {
	t.Parallel()
	const id = "rest:conversation"
	store := newContractOutboxStore(t, contractSessionCAS-1)
	fsm := NewFSM(store)
	record := &lobslawv1.SessionAppendRecord{
		Session:  &lobslawv1.SessionRecord{Id: id, FirstSeq: 1, NextSeq: 2},
		Messages: []*lobslawv1.SessionMessage{{SessionId: id, Seq: 1, Content: "first"}},
	}
	raw := func(index uint64) *raft.Log {
		t.Helper()
		data, err := proto.Marshal(&lobslawv1.LogEntry{
			Op: lobslawv1.LogOp_LOG_OP_PUT, Id: id,
			Payload: &lobslawv1.LogEntry_SessionAppend{SessionAppend: record},
		})
		if err != nil {
			t.Fatal(err)
		}
		return &raft.Log{Index: index, Data: data}
	}
	node := &RaftNode{fsm: fsm}
	legacy := raw(1)
	if err := node.validateProposal(legacy.Data); err != nil {
		t.Fatal(err)
	}
	if result := fsm.Apply(legacy); result != nil {
		t.Fatalf("old-format append below activation: %v", result)
	}
	record.ExpectedSession = proto.CloneOf(record.Session)
	record.Session.Summary, record.Session.SummaryThroughSeq = "first message", 1
	record.Messages = nil
	conditional := raw(3)
	if err := node.validateProposal(conditional.Data); !errors.Is(err, ErrProposalRefused) {
		t.Fatalf("conditional proposal below activation: %v", err)
	}
	if err := store.update(func(tx *bolt.Tx) error { return activateContract(tx, contractSessionCAS, store.cipher) }); err != nil {
		t.Fatal(err)
	}
	legacy.Index = 2
	if result := fsm.Apply(legacy); result != ErrClaimConflict {
		t.Fatalf("legacy entry racing activation: %v", result)
	}
	if got := storedLastApplied(t, store); got != legacy.Index {
		t.Fatalf("conflict left the apply watermark at %d, want %d", got, legacy.Index)
	}
	if result := fsm.Apply(conditional); result != nil {
		t.Fatalf("conditional summary after activation: %v", result)
	}
	got, err := NewSessionService(nil, store, SessionConfig{}).LoadTranscript(t.Context(), SessionRef{Channel: "rest", ChannelID: "conversation"})
	if err != nil || got.Summary != "first message" || got.SummaryThroughSeq != 1 || len(got.Messages) != 0 {
		t.Fatalf("transcript after activation: %+v, %v", got, err)
	}
}
