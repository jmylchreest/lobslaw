package memory

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"

	"github.com/hashicorp/raft"
	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func newOutboxStore(t *testing.T) (*Store, string) {
	t.Helper()
	s, path := newTestStore(t)
	if err := s.loadDB().Update(func(tx *bolt.Tx) error { return activateContract(tx, 3, s.cipher) }); err != nil {
		t.Fatal(err)
	}
	return s, path
}

func newOutboxServiceStack(t *testing.T) *Service {
	t.Helper()
	svc := newTestServiceStack(t)
	for target := uint32(2); target <= 3; target++ {
		activateOutboxServiceContract(t, svc, target)
	}
	return svc
}

func activateOutboxServiceContract(t *testing.T, svc *Service, target uint32) {
	t.Helper()
	state, err := svc.store.ContractState()
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"prepare", "finalize"} {
		if _, err := svc.raft.ChangeUpgrade(t.Context(), &lobslawv1.ChangeUpgradeRequest{Action: action, TransitionId: fmt.Sprintf("outbox-%d", target), Target: target, ExpectedEpoch: state.Epoch}); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), testRaftTimeout)
	defer cancel()
	ticker := time.NewTicker(testRaftPollInterval)
	defer ticker.Stop()
	for {
		state, err := svc.store.ContractState()
		if err != nil {
			t.Fatal(err)
		}
		if state.Active == target {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("contract %d did not become active: %+v", target, state)
		case <-ticker.C:
		}
	}
}

type outboxApplier struct {
	fsm   *FSM
	calls int
}

func (a *outboxApplier) ApplyOrForward(_ context.Context, raw []byte, _ time.Duration) (any, error) {
	a.calls++
	return a.fsm.Apply(&raft.Log{Data: raw}), nil
}

func (a *outboxApplier) EmbeddingOutboxActive() bool {
	state, err := a.fsm.store.ContractState()
	return err == nil && state.Active >= 3
}

type outboxEmbedder struct {
	calls int
	embed func(context.Context, string) ([]float32, error)
}

func (e *outboxEmbedder) Embed(ctx context.Context, text string) ([]float32, error) {
	e.calls++
	return e.embed(ctx, text)
}

func (*outboxEmbedder) Model() string { return "outbox-test" }

func readOutbox(t *testing.T, s *Store, id string) *lobslawv1.EmbedOutboxRecord {
	t.Helper()
	raw, err := s.Get(BucketEmbedOutbox, id)
	if err != nil {
		t.Fatal(err)
	}
	var entry lobslawv1.EmbedOutboxRecord
	if err := proto.Unmarshal(raw, &entry); err != nil {
		t.Fatal(err)
	}
	return &entry
}

func requireOutboxStats(t *testing.T, s *Store, wantDepth, wantFailed int) {
	t.Helper()
	depth, failed, err := s.EmbedOutboxStats()
	if err != nil || depth != wantDepth || failed != wantFailed {
		t.Fatalf("outbox depth=%d failed=%d err=%v, want %d/%d", depth, failed, err, wantDepth, wantFailed)
	}
}

func TestEmbeddingOutboxIngestPending(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"unavailable", "provider failure", "empty vector"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, _ := newOutboxStore(t)
			if err := s.loadDB().Update(func(tx *bolt.Tx) error { return activateContract(tx, 7, s.cipher) }); err != nil {
				t.Fatal(err)
			}
			a := &outboxApplier{fsm: NewFSM(s)}
			var embedder Embedder
			if name != "unavailable" {
				embedder = &outboxEmbedder{embed: func(context.Context, string) ([]float32, error) {
					if name == "provider failure" {
						return nil, errors.New("provider down")
					}
					return nil, nil
				}}
			}
			ingester, err := NewEpisodicIngester(a, 0, embedder)
			if err != nil {
				t.Fatal(err)
			}
			if err := ingester.IngestTurn(t.Context(), EpisodicTurn{ConnectorProvenance: turn.ProvenanceClean, Owner: "user:alice", UserMessage: "I live in Leeds", CompletedAt: fixedNow()}); err != nil {
				t.Fatal(err)
			}
			if a.calls != 1 {
				t.Fatalf("ingest made %d Raft entries, want one atomic write", a.calls)
			}
			if err := s.ForEach(BucketEpisodicRecords, func(id string, _ []byte) error {
				entry := readOutbox(t, s, id)
				if entry.RecordId != id || entry.Attempts != 0 || entry.Failed {
					t.Errorf("unexpected pending entry: %v", entry)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			requireOutboxStats(t, s, 1, 0)
		})
	}
}

func TestEmbeddingOutboxImmediateSuccessClearsPending(t *testing.T) {
	t.Parallel()
	s, _ := newOutboxStore(t)
	a := &outboxApplier{fsm: NewFSM(s)}
	if _, err := Remember(ownedCtx(), a, fixedEmbedder{}, 0, &lobslawv1.EpisodicRecord{Event: "Leeds"}); err != nil {
		t.Fatal(err)
	}
	requireOutboxStats(t, s, 0, 0)
}

func TestDreamDrainsEmbeddingOutboxAndRestoresSearch(t *testing.T) {
	t.Parallel()
	svc := newOutboxServiceStack(t)
	rec := &lobslawv1.EpisodicRecord{Id: "leeds", Context: "I live in Leeds", Retention: lobslawv1.Retention_RETENTION_LONG_TERM, Timestamp: timestamppb.Now()}
	failing := &outboxEmbedder{embed: func(context.Context, string) ([]float32, error) { return nil, errors.New("provider down") }}
	if _, err := Remember(ownedCtx(), svc.raft, failing, 0, rec); err != nil {
		t.Fatal(err)
	}
	requireOutboxStats(t, svc.store, 1, 0)
	query := &lobslawv1.SearchRequest{Embedding: []float32{0.1, 0.2}, Limit: 10}
	before, err := svc.Search(ownedCtx(), query)
	if err != nil || len(before.Hits) != 0 {
		t.Fatalf("before Dream: hits=%v err=%v", before, err)
	}
	svc.SetEmbedder(fixedEmbedder{})
	if _, err := svc.DreamRunner().Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.store.Get(BucketEmbedOutbox, rec.Id); !IsNotFound(err) {
		t.Fatalf("successful embedding still queued: %v", err)
	}
	after, err := svc.Search(ownedCtx(), query)
	if err != nil || len(after.GetHits()) != 1 {
		t.Fatalf("after Dream: hits=%v err=%v", after, err)
	}
	v := after.Hits[0]
	if v.Owner != rec.Owner || v.Visibility != rec.Visibility || v.SessionRef != rec.SessionRef || v.Retention != rec.Retention || !proto.Equal(v.CreatedAt, rec.Timestamp) || len(v.SourceIds) != 1 || v.SourceIds[0] != rec.Id || v.Text != rec.Context || v.Scope != "episodic" || v.EmbeddingModel != "test-model" || v.Norm == 0 {
		t.Fatalf("retry lost vector metadata: %v", v)
	}
}

func TestEmbeddingOutboxBackoffAndVisibleFailure(t *testing.T) {
	t.Parallel()
	svc := newOutboxServiceStack(t)
	if _, err := Remember(ownedCtx(), svc.raft, nil, 0, &lobslawv1.EpisodicRecord{Id: "a", Event: "Leeds"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Remember(ownedCtx(), svc.raft, nil, 0, &lobslawv1.EpisodicRecord{Id: "b", Event: "York"}); err != nil {
		t.Fatal(err)
	}
	e := &outboxEmbedder{embed: func(context.Context, string) ([]float32, error) { return nil, errors.New("provider down") }}
	svc.SetEmbedder(e)
	d := svc.DreamRunner()
	now := fixedNow()
	for attempt := uint32(1); attempt <= embedOutboxMaxAttempts; attempt++ {
		if err := d.drainEmbeddings(t.Context(), now); err != nil {
			t.Fatal(err)
		}
		entry := readOutbox(t, svc.store, "a")
		if entry.Attempts != attempt || entry.Failed != (attempt == embedOutboxMaxAttempts) {
			t.Fatalf("attempt %d: %v", attempt, entry)
		}
		if e.calls != int(attempt) {
			t.Fatalf("provider was hammered: calls=%d attempts=%d", e.calls, attempt)
		}
		if err := d.drainEmbeddings(t.Context(), now.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		if e.calls != int(attempt) {
			t.Fatal("breaker retried during cooldown")
		}
		now = entry.RetryAfter.AsTime()
	}
	requireOutboxStats(t, svc.store, 2, 1)
	if err := svc.store.Delete(BucketEpisodicRecords, "b"); err != nil {
		t.Fatal(err)
	}
	if err := d.drainEmbeddings(t.Context(), now.Add(embedOutboxMaxBackoff)); err != nil {
		t.Fatal(err)
	}
	if e.calls != int(embedOutboxMaxAttempts) {
		t.Fatal("a failed entry was retried")
	}
	requireOutboxStats(t, svc.store, 1, 1)
}

func TestEmbeddingOutboxBackfillOnce(t *testing.T) {
	t.Parallel()
	s, _ := newOutboxStore(t)
	f := NewFSM(s)
	for _, id := range []string{"missing", "empty", "covered-1", "covered-2", "failed"} {
		seedEpisodic(t, s, &lobslawv1.EpisodicRecord{Id: id, Event: "legacy"})
	}
	putRaw(t, s, BucketVectorRecords, "summary", &lobslawv1.VectorRecord{Id: "summary", SourceIds: []string{"covered-1", "covered-2"}, Embedding: []float32{1}})
	putRaw(t, s, BucketVectorRecords, "no-embedding", &lobslawv1.VectorRecord{Id: "no-embedding", SourceIds: []string{"empty"}})
	putRaw(t, s, BucketEmbedOutbox, "failed", &lobslawv1.EmbedOutboxRecord{RecordId: "failed", Attempts: embedOutboxMaxAttempts, Failed: true})
	entry := &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_PUT, Payload: &lobslawv1.LogEntry_EmbedOutboxUpdate{EmbedOutboxUpdate: &lobslawv1.EmbedOutboxUpdate{Backfill: true}}}
	if res := applyEntry(t, f, entry); res != nil {
		t.Fatal(res)
	}
	requireOutboxStats(t, s, 3, 1)
	for _, id := range []string{"missing", "empty"} {
		if readOutbox(t, s, id).Attempts != 0 {
			t.Fatal("backfilled entry has attempts")
		}
	}
	seedEpisodic(t, s, &lobslawv1.EpisodicRecord{Id: "later-legacy"})
	if res := applyEntry(t, NewFSM(s), entry); res != nil {
		t.Fatal(res)
	}
	requireOutboxStats(t, s, 3, 1)
}

func TestEmbeddingOutboxForgetDuringRetryCannotResurrect(t *testing.T) {
	t.Parallel()
	svc := newOutboxServiceStack(t)
	for _, action := range []string{"forget", "offline purge", "source changed"} {
		t.Run(action, func(t *testing.T) {
			id := action
			if _, err := Remember(ownedCtx(), svc.raft, nil, 0, &lobslawv1.EpisodicRecord{Id: id, Event: "Leeds"}); err != nil {
				t.Fatal(err)
			}
			e := &outboxEmbedder{embed: func(context.Context, string) ([]float32, error) {
				switch action {
				case "forget":
					if _, err := svc.Forget(ownedCtx(), &lobslawv1.ForgetRequest{Ids: []string{id}}); err != nil {
						t.Fatal(err)
					}
				case "offline purge":
					if err := ApplyForgetPlan(svc.store, ForgetPlan{Matched: []string{id}}); err != nil {
						t.Fatal(err)
					}
				case "source changed":
					if _, err := Remember(ownedCtx(), svc.raft, nil, 0, &lobslawv1.EpisodicRecord{Id: id, Event: "York"}); err != nil {
						t.Fatal(err)
					}
				}
				return []float32{1}, nil
			}}
			svc.SetEmbedder(e)
			if err := svc.DreamRunner().drainEmbeddings(t.Context(), fixedNow()); err != nil {
				t.Fatal(err)
			}
			depth := 0
			if action == "source changed" {
				depth = 1
			}
			requireOutboxStats(t, svc.store, depth, 0)
			if err := svc.store.ForEach(BucketVectorRecords, func(_ string, _ []byte) error {
				t.Error("stale retry resurrected a vector")
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestEmbeddingOutboxSnapshotRestore(t *testing.T) {
	t.Parallel()
	s, _ := newOutboxStore(t)
	f := NewFSM(s)
	if _, err := Remember(ownedCtx(), &outboxApplier{fsm: f}, nil, 0, &lobslawv1.EpisodicRecord{Id: "pending", Event: "Leeds"}); err != nil {
		t.Fatal(err)
	}
	putRaw(t, s, BucketEmbedOutbox, "failed", &lobslawv1.EmbedOutboxRecord{RecordId: "failed", Attempts: embedOutboxMaxAttempts, Failed: true, RetryAfter: timestamppb.New(fixedNow())})
	if res := applyEntry(t, f, &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_PUT, Payload: &lobslawv1.LogEntry_EmbedOutboxUpdate{EmbedOutboxUpdate: &lobslawv1.EmbedOutboxUpdate{Backfill: true}}}); res != nil {
		t.Fatal(res)
	}
	snap, err := f.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Release()
	image := &failureSnapshotSink{}
	if err := snap.Persist(image); err != nil {
		t.Fatal(err)
	}
	restored, err := OpenStore(filepath.Join(t.TempDir(), "state.db"), s.key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restored.Close() }()
	if err := NewFSM(restored).Restore(io.NopCloser(bytes.NewReader(image.Bytes()))); err != nil {
		t.Fatal(err)
	}
	requireOutboxStats(t, restored, 2, 1)
	if got := readOutbox(t, restored, "failed"); got.Attempts != embedOutboxMaxAttempts || !got.Failed || !got.RetryAfter.AsTime().Equal(fixedNow()) {
		t.Fatalf("failed state changed on restore: %v", got)
	}
	if _, err := restored.Get(BucketRaftMeta, embedOutboxBackfillKey); err != nil {
		t.Fatal("backfill marker lost on restore:", err)
	}
}

func TestEmbeddingOutboxSourceWriteRollsBack(t *testing.T) {
	t.Parallel()
	s, _ := newOutboxStore(t)
	if err := s.loadDB().Update(func(tx *bolt.Tx) error { return tx.DeleteBucket([]byte(BucketEmbedOutbox)) }); err != nil {
		t.Fatal(err)
	}
	if _, err := Remember(ownedCtx(), &outboxApplier{fsm: NewFSM(s)}, nil, 0, &lobslawv1.EpisodicRecord{Id: "rollback", Event: "Leeds"}); err == nil {
		t.Fatal("source committed without an outbox")
	}
	if _, err := s.Get(BucketEpisodicRecords, "rollback"); !IsNotFound(err) {
		t.Fatalf("source survived failed transaction: %v", err)
	}
}

func TestDreamBackfillsLegacyEmbeddingsAutomatically(t *testing.T) {
	t.Parallel()
	svc := newOutboxServiceStack(t)
	seedEpisodic(t, svc.store, &lobslawv1.EpisodicRecord{Id: "legacy", Event: "Leeds", Owner: "user:alice", Visibility: lobslawv1.Visibility_VISIBILITY_PRIVATE, Retention: lobslawv1.Retention_RETENTION_LONG_TERM})
	requireOutboxStats(t, svc.store, 0, 0)
	if err := svc.store.Delete(BucketRaftMeta, embedOutboxBackfillKey); err != nil {
		t.Fatal(err)
	}
	svc.SetEmbedder(fixedEmbedder{})
	if _, err := svc.DreamRunner().Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	result, err := svc.Search(ownedCtx(), &lobslawv1.SearchRequest{Embedding: []float32{0.1, 0.2}})
	if err != nil || len(result.GetHits()) != 1 || result.Hits[0].SourceIds[0] != "legacy" {
		t.Fatalf("legacy memory was not recovered: %v, %v", result, err)
	}
}

func TestEmbeddingOutboxCancellationPreservesPending(t *testing.T) {
	t.Parallel()
	svc := newOutboxServiceStack(t)
	if _, err := Remember(ownedCtx(), svc.raft, nil, 0, &lobslawv1.EpisodicRecord{Id: "pending", Event: "Leeds"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	svc.SetEmbedder(&outboxEmbedder{embed: func(context.Context, string) ([]float32, error) {
		cancel()
		return nil, context.Canceled
	}})
	if err := svc.DreamRunner().drainEmbeddings(ctx, fixedNow()); !errors.Is(err, context.Canceled) {
		t.Fatalf("drain cancellation: %v", err)
	}
	if got := readOutbox(t, svc.store, "pending"); got.Attempts != 0 || got.Failed {
		t.Fatalf("cancelled drain consumed an attempt: %v", got)
	}
}

func TestEmbeddingOutboxArchiveDeletionRemovesPending(t *testing.T) {
	t.Parallel()
	s, _ := newOutboxStore(t)
	f := NewFSM(s)
	if _, err := Remember(ownedCtx(), &outboxApplier{fsm: f}, nil, 0, &lobslawv1.EpisodicRecord{Id: "pending", Event: "Leeds"}); err != nil {
		t.Fatal(err)
	}
	if err := s.loadDB().Update(func(tx *bolt.Tx) error {
		_, err := f.applyArchiveMutation(tx, &lobslawv1.ArchiveMutation{Kind: "episodic", Id: "pending", Delete: true})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	requireOutboxStats(t, s, 0, 0)
}

func TestEmbeddingOutboxConcurrentDrainsDoNotDuplicateCalls(t *testing.T) {
	t.Parallel()
	svc := newOutboxServiceStack(t)
	if _, err := Remember(ownedCtx(), svc.raft, nil, 0, &lobslawv1.EpisodicRecord{Id: "pending", Event: "Leeds"}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	e := &outboxEmbedder{embed: func(ctx context.Context, _ string) ([]float32, error) {
		close(started)
		select {
		case <-release:
			return []float32{1}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}}
	svc.SetEmbedder(e)
	d := svc.DreamRunner()
	done := make(chan error, 1)
	go func() { done <- d.drainEmbeddings(t.Context(), fixedNow()) }()
	<-started
	secondErr := d.drainEmbeddings(t.Context(), fixedNow())
	close(release)
	firstErr := <-done
	if firstErr != nil || secondErr != nil || e.calls != 1 {
		t.Fatalf("overlapping drains: first=%v second=%v calls=%d", firstErr, secondErr, e.calls)
	}
	requireOutboxStats(t, svc.store, 0, 0)
}

func TestEmbeddingOutboxForgetDuringImmediateEmbedCannotResurrect(t *testing.T) {
	t.Parallel()
	s, _ := newOutboxStore(t)
	f := NewFSM(s)
	e := &outboxEmbedder{embed: func(context.Context, string) ([]float32, error) {
		entry := &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_DELETE, Id: "forgotten", Payload: &lobslawv1.LogEntry_EpisodicRecord{EpisodicRecord: &lobslawv1.EpisodicRecord{Id: "forgotten"}}}
		if res := applyEntry(t, f, entry); res != nil {
			t.Fatal(res)
		}
		return []float32{1}, nil
	}}
	if _, err := Remember(ownedCtx(), &outboxApplier{fsm: f}, e, 0, &lobslawv1.EpisodicRecord{Id: "forgotten", Event: "Leeds"}); err != nil {
		t.Fatal(err)
	}
	requireOutboxStats(t, s, 0, 0)
	if err := s.ForEach(BucketVectorRecords, func(_ string, _ []byte) error {
		t.Error("immediate embed resurrected a forgotten memory")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestEmbeddingOutboxRewriteDoesNotRequeue(t *testing.T) {
	t.Parallel()
	s, _ := newOutboxStore(t)
	f := NewFSM(s)
	put := func(rec *lobslawv1.EpisodicRecord) {
		t.Helper()
		raw, err := proto.Marshal(&lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_PUT, Id: rec.Id, Payload: &lobslawv1.LogEntry_EpisodicRecord{EpisodicRecord: rec}})
		if err != nil {
			t.Fatal(err)
		}
		if res := f.Apply(&raft.Log{Data: raw}); res != nil {
			t.Fatalf("apply: %v", res)
		}
	}
	put(&lobslawv1.EpisodicRecord{Id: "rec-1", Event: "the boiler was serviced"})
	requireOutboxStats(t, s, 1, 0)
	vec := &lobslawv1.VectorRecord{Id: "vec-1", Embedding: []float32{1, 0}, SourceIds: []string{"rec-1"}}
	raw, err := proto.Marshal(&lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_PUT, Id: vec.Id, Payload: &lobslawv1.LogEntry_VectorRecord{VectorRecord: vec}})
	if err != nil {
		t.Fatal(err)
	}
	if res := f.Apply(&raft.Log{Data: raw}); res != nil {
		t.Fatalf("apply vector: %v", res)
	}
	requireOutboxStats(t, s, 0, 0)
	put(&lobslawv1.EpisodicRecord{Id: "rec-1", Event: "the boiler was serviced", Visibility: lobslawv1.Visibility_VISIBILITY_PRIVATE})
	requireOutboxStats(t, s, 0, 0)
}
