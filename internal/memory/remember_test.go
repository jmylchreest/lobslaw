package memory

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/turn"
)

type captureApplier struct{ entries []*lobslawv1.LogEntry }

func (c *captureApplier) ApplyOrForward(_ context.Context, data []byte, _ time.Duration) (any, error) {
	var e lobslawv1.LogEntry
	if err := proto.Unmarshal(data, &e); err != nil {
		return nil, err
	}
	c.entries = append(c.entries, &e)
	return nil, nil
}

type fixedEmbedder struct{}

func (fixedEmbedder) Embed(context.Context, string) ([]float32, error) {
	return []float32{0.1, 0.2}, nil
}
func (fixedEmbedder) Model() string { return "test-model" }

func ownedCtx() context.Context {
	return turn.WithIdentity(context.Background(), turn.Identity{
		Principal: identity.User("alice"), Channel: "telegram", ChannelID: "-100",
	})
}

// LocalOnly is the one door check: Remember refuses before any raft apply
// or outbox write, so a local-only turn cannot leak its memory to a remote
// embedder through a background context carrying no restriction.
func TestRememberRefusesLocalOnly(t *testing.T) {
	t.Parallel()

	raft := &captureApplier{}
	ctx := turn.WithRestrictions(ownedCtx(), &lobslawv1.WorkRestrictions{LocalOnly: true})
	_, err := Remember(ctx, raft, fixedEmbedder{}, 0, &lobslawv1.EpisodicRecord{
		Event: "secret meeting", Context: "The CEO said the deal is off.",
	})
	if !errors.Is(err, turn.ErrLocalOnly) {
		t.Fatalf("Remember under LocalOnly = %v; want ErrLocalOnly", err)
	}
	if len(raft.entries) != 0 {
		t.Errorf("LocalOnly turn applied %d entries; must refuse before raft apply or outbox write", len(raft.entries))
	}
}

// Everything a complete memory needs, in one place.
//
// There used to be three doors — conversation ingest, Service.EpisodicAdd
// and the memory_* tools — and only ingest was complete. The other two
// each assembled a record by hand and applied it, and each missed the
// same two things: ownership, without which nobody can read the record,
// and the vector, without which nothing can find it by meaning.
func TestRememberStampsOwnershipAndIndexes(t *testing.T) {
	t.Parallel()

	raft := &captureApplier{}
	id, err := Remember(ownedCtx(), raft, fixedEmbedder{}, 0, &lobslawv1.EpisodicRecord{
		Event: "moved house", Context: "The user moved to Leeds.",
	})
	if err != nil {
		t.Fatalf("Remember: %v", err)
	}
	if id == "" {
		t.Error("no id returned")
	}

	var epi *lobslawv1.EpisodicRecord
	var vec *lobslawv1.VectorRecord
	for _, e := range raft.entries {
		if r := e.GetEpisodicRecord(); r != nil {
			epi = r
		}
		if v := e.GetVectorRecord(); v != nil {
			vec = v
		}
	}
	if epi == nil {
		t.Fatal("no episodic record written")
	}
	if vec == nil {
		t.Fatal("no vector written; the memory is findable only by lexical fallback")
	}
	if epi.Owner != "user:alice" {
		t.Errorf("Owner = %q, want user:alice — stamped from the turn", epi.Owner)
	}
	if epi.Visibility != lobslawv1.Visibility_VISIBILITY_PRIVATE {
		t.Errorf("Visibility = %v, want PRIVATE", epi.Visibility)
	}
	if epi.SessionRef != "telegram:-100" {
		t.Errorf("SessionRef = %q, want telegram:-100", epi.SessionRef)
	}
	if vec.Owner != epi.Owner || vec.Visibility != epi.Visibility || vec.SessionRef != epi.SessionRef {
		t.Error("the vector does not carry the record's ownership; search reads vectors, " +
			"so that is the same leak wearing a different hat")
	}
}

// A caller that knows better keeps its own answer. Ingest resolves the
// turn's principal before calling in, and must not have it overwritten.
func TestRememberDoesNotOverwriteWhatTheCallerSet(t *testing.T) {
	t.Parallel()

	raft := &captureApplier{}
	if _, err := Remember(ownedCtx(), raft, nil, 0, &lobslawv1.EpisodicRecord{
		Event: "x", Owner: "user:bob", SessionRef: "slack:C1",
	}); err != nil {
		t.Fatalf("Remember: %v", err)
	}
	got := raft.entries[0].GetEpisodicRecord()
	if got.Owner != "user:bob" {
		t.Errorf("Owner = %q; the caller's own answer was overwritten", got.Owner)
	}
	if got.SessionRef != "slack:C1" {
		t.Errorf("SessionRef = %q; the caller's own answer was overwritten", got.SessionRef)
	}
}

// Refused, not stored. A record nobody owns reports success and loses
// the memory, which is worse than failing where somebody can see it.
func TestRememberRefusesARecordNobodyCouldRead(t *testing.T) {
	t.Parallel()

	raft := &captureApplier{}
	if _, err := Remember(context.Background(), raft, nil, 0, &lobslawv1.EpisodicRecord{Event: "x"}); err == nil {
		t.Error("an ownerless write succeeded; it stored something nobody can read")
	}
	if len(raft.entries) != 0 {
		t.Errorf("%d entries were applied despite the refusal", len(raft.entries))
	}
}

// No embedder is not an error: the episodic record is the memory, the
// vector is an index over it, and a node without embeddings still
// remembers.
func TestRememberWithoutAnEmbedderStillStores(t *testing.T) {
	t.Parallel()

	raft := &captureApplier{}
	if _, err := Remember(ownedCtx(), raft, nil, 0, &lobslawv1.EpisodicRecord{Event: "x"}); err != nil {
		t.Fatalf("Remember: %v", err)
	}
	if len(raft.entries) != 1 || raft.entries[0].GetEpisodicRecord() == nil {
		t.Error("the episodic record was not written")
	}
}

// #476. A caller that has already given up must not submit its write.
func TestRememberDoesNotSubmitForACancelledCaller(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	ctx, cancel := context.WithCancel(ownedCtx())
	cancel()
	if _, err := Remember(ctx, svc.raft, nil, 0, &lobslawv1.EpisodicRecord{Id: "abandoned", Event: "never asked for"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Remember after cancellation = %v; want context.Canceled", err)
	}
	if _, err := svc.store.Get(BucketEpisodicRecords, "abandoned"); !IsNotFound(err) {
		t.Fatalf("the abandoned write was committed: %v", err)
	}
}

// cancellingEmbedder cancels the caller mid-embed, after the record commits.
type cancellingEmbedder struct {
	fixedEmbedder
	cancel context.CancelFunc
}

func (e cancellingEmbedder) Embed(ctx context.Context, text string) ([]float32, error) {
	e.cancel()
	return e.fixedEmbedder.Embed(ctx, text)
}

// Cancelled between record and vector: the record stays, no vector is written.
func TestRememberKeepsTheRecordButSubmitsNoVectorAfterCancellation(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	ctx, cancel := context.WithCancel(ownedCtx())
	defer cancel()
	id, err := Remember(ctx, svc.raft, cancellingEmbedder{cancel: cancel}, 0, &lobslawv1.EpisodicRecord{Id: "kept", Event: "the boiler was serviced"})
	if err != nil || id != "kept" {
		t.Fatalf("Remember = %q, %v; the record committed before the cancellation", id, err)
	}
	if _, err := svc.store.Get(BucketEpisodicRecords, "kept"); err != nil {
		t.Fatalf("the record is missing: %v", err)
	}
	vectors := 0
	if err := svc.store.ForEach(BucketVectorRecords, func(string, []byte) error { vectors++; return nil }); err != nil {
		t.Fatal(err)
	}
	if vectors != 0 {
		t.Fatalf("%d vector(s) written after the caller cancelled", vectors)
	}
}
