package memory

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestForgetRefusesEmptyQuery(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	_, err := svc.Forget(context.Background(), &lobslawv1.ForgetRequest{})
	if err == nil {
		t.Fatal("expected InvalidArgument for unfiltered forget")
	}
	st, _ := status.FromError(err)
	if st.Code() != codes.InvalidArgument {
		t.Errorf("code = %v, want InvalidArgument", st.Code())
	}
}

func TestForgetBySubstring(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	ctx := context.Background()

	// Store three records; forget should match two of them.
	for _, rec := range []*lobslawv1.VectorRecord{
		{Id: "v-1", Embedding: []float32{1}, Text: "banking PIN is 1234"},
		{Id: "v-2", Embedding: []float32{1}, Text: "grocery list"},
		{Id: "v-3", Embedding: []float32{1}, Text: "bank account number xx1234"},
	} {
		if _, err := svc.Store(ctx, &lobslawv1.StoreRequest{Record: rec}); err != nil {
			t.Fatal(err)
		}
	}

	resp, err := svc.Forget(ctx, &lobslawv1.ForgetRequest{Query: "bank"})
	if err != nil {
		t.Fatalf("Forget: %v", err)
	}
	if resp.RecordsRemoved != 2 {
		t.Errorf("direct = %d, want 2", resp.RecordsRemoved)
	}

	// v-2 should survive.
	if _, err := svc.Recall(ctx, &lobslawv1.RecallRequest{Id: "v-2"}); err != nil {
		t.Errorf("v-2 should still exist: %v", err)
	}
	if _, err := svc.Recall(ctx, &lobslawv1.RecallRequest{Id: "v-1"}); err == nil {
		t.Error("v-1 should have been forgotten")
	}
	if _, err := svc.Recall(ctx, &lobslawv1.RecallRequest{Id: "v-3"}); err == nil {
		t.Error("v-3 should have been forgotten")
	}
}

func TestForgetByQueryAfterDreamMerge(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		pending bool
	}{
		{name: "indexed"},
		{name: "pending embedding", pending: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc := newOutboxServiceStack(t)
			ctx := t.Context()
			const query = "medical summary"
			merged := mergeMemoryForForget(t, svc, tc.pending)
			mergedID := merged.Id
			search := &lobslawv1.SearchRequest{Embedding: []float32{1, 0, 0, 0}}
			before, err := svc.Search(ctx, search)
			if err != nil {
				t.Fatal(err)
			}
			forgottenIDs := []string{mergedID, "derived", "derived-vector"}
			if tc.pending {
				if len(before.Hits) != 0 || readOutbox(t, svc.store, mergedID).RecordId != mergedID {
					t.Fatal("merged memory should be queued without a vector")
				}
			} else {
				if len(before.Hits) != 1 || before.Hits[0].Text != merged.Context {
					t.Fatalf("merged memory should be searchable: %v", before)
				}
				forgottenIDs = append(forgottenIDs, before.Hits[0].Id)
			}

			// Derived text does not match the query, and partial provenance must still trigger the sweep.
			for _, rec := range []*lobslawv1.EpisodicRecord{
				{Id: "derived", Event: "later recollection", SourceIds: []string{mergedID, "survivor"}},
				{Id: "survivor", Event: "grocery list"},
			} {
				rec.ConnectorProvenance = lobslawv1.ConnectorProvenance_CONNECTOR_PROVENANCE_CLEAN
				rec.Owner = "user:alice"
				if _, err := Remember(ctx, svc.raft, nil, 0, rec); err != nil {
					t.Fatal(err)
				}
			}
			derived := &lobslawv1.VectorRecord{Id: "derived-vector", Text: "later recollection", SourceIds: []string{mergedID}}
			if !tc.pending {
				derived.Embedding = search.Embedding
			}
			if _, err := svc.Store(ctx, &lobslawv1.StoreRequest{Record: derived}); err != nil {
				t.Fatal(err)
			}
			resp, err := svc.Forget(ctx, &lobslawv1.ForgetRequest{Query: query})
			if err != nil {
				t.Fatal(err)
			}
			if resp.RecordsRemoved == 0 || resp.ConsolidationsReforged != 2 {
				t.Errorf("Forget = %v; want direct matches and two derived records swept", resp)
			}
			for _, id := range forgottenIDs {
				for _, bucket := range []string{BucketEpisodicRecords, BucketVectorRecords, BucketEmbedOutbox} {
					if _, err := svc.store.Get(bucket, id); !IsNotFound(err) {
						t.Errorf("forgotten %s/%s remains: %v", bucket, id, err)
					}
				}
			}
			after, err := svc.Search(ctx, search)
			if err != nil || len(after.GetHits()) != 0 {
				t.Errorf("forgotten memories still searchable: %v, err = %v", after, err)
			}
			if _, err := svc.store.Get(BucketEpisodicRecords, "survivor"); err != nil {
				t.Errorf("unmatched source should survive: %v", err)
			}
			requireOutboxStats(t, svc.store, 1, 0)
		})
	}
}

func mergeMemoryForForget(t *testing.T, svc *Service, pending bool) *lobslawv1.EpisodicRecord {
	t.Helper()
	activateProvenanceContract(t, svc, 7)
	ctx := t.Context()
	embedder := stubEmbedder{model: "stub"}
	for _, rec := range []*lobslawv1.EpisodicRecord{
		{Id: "a", Event: "visited the doctor"},
		{Id: "b", Event: "attended an appointment"},
	} {
		rec.ConnectorProvenance = lobslawv1.ConnectorProvenance_CONNECTOR_PROVENANCE_CLEAN
		rec.Owner = "user:alice"
		rec.Retention = lobslawv1.Retention_RETENTION_LONG_TERM
		if _, err := Remember(ctx, svc.raft, embedder, 0, rec); err != nil {
			t.Fatal(err)
		}
	}

	adj := &stubAdjudicator{verdict: &Adjudication{Verdict: VerdictMerge, Consolidated: "private medical summary"}}
	d := mergeRunner(t, svc, adj)
	if pending {
		d.embedder = nil
	}
	out, err := d.mergePhase(ctx, fixedNow())
	if err != nil || out.Merged != 1 {
		t.Fatalf("Dream merge = %+v, err = %v; want one merge", out, err)
	}
	for _, id := range []string{"a", "b"} {
		if _, err := svc.store.Get(BucketEpisodicRecords, id); !IsNotFound(err) {
			t.Fatalf("source %q survived Dream: %v", id, err)
		}
	}
	log, err := ListConsolidations(svc.store, ConsolidationQuery{})
	if err != nil || len(log) != 1 {
		t.Fatalf("consolidation log = %v, err = %v; want one merge", log, err)
	}
	mergedID := log[0].ResultId
	raw, err := svc.store.Get(BucketEpisodicRecords, mergedID)
	if err != nil {
		t.Fatal(err)
	}
	var merged lobslawv1.EpisodicRecord
	if err := proto.Unmarshal(raw, &merged); err != nil {
		t.Fatal(err)
	}
	if len(merged.SourceIds) != 2 || merged.Event != adj.verdict.Consolidated {
		t.Fatalf("merged memory lost text or provenance: %v", &merged)
	}
	return &merged
}

func TestForgetByQueryMatchesConsolidatedVector(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	ctx := t.Context()
	if _, err := svc.Store(ctx, &lobslawv1.StoreRequest{Record: &lobslawv1.VectorRecord{Id: "summary", Text: "medical summary", Embedding: []float32{1}, SourceIds: []string{"deleted-source"}}}); err != nil {
		t.Fatal(err)
	}
	resp, err := svc.Forget(ctx, &lobslawv1.ForgetRequest{Query: "medical"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.RecordsRemoved != 1 {
		t.Errorf("direct = %d, want 1", resp.RecordsRemoved)
	}
	if _, err := svc.store.Get(BucketVectorRecords, "summary"); !IsNotFound(err) {
		t.Errorf("matching consolidated vector remains: %v", err)
	}
}

func TestForgetBeforeTimestamp(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	ctx := context.Background()

	oldTime := time.Now().Add(-48 * time.Hour)
	newTime := time.Now()

	// Seed records with explicit timestamps.
	for _, rec := range []*lobslawv1.VectorRecord{
		{Id: "old-1", Embedding: []float32{1}, Text: "stale", CreatedAt: timestamppb.New(oldTime)},
		{Id: "new-1", Embedding: []float32{1}, Text: "fresh", CreatedAt: timestamppb.New(newTime)},
	} {
		if _, err := svc.Store(ctx, &lobslawv1.StoreRequest{Record: rec}); err != nil {
			t.Fatal(err)
		}
	}

	cutoff := time.Now().Add(-24 * time.Hour)
	resp, err := svc.Forget(ctx, &lobslawv1.ForgetRequest{
		Before: timestamppb.New(cutoff),
	})
	if err != nil {
		t.Fatalf("Forget: %v", err)
	}
	if resp.RecordsRemoved != 1 {
		t.Errorf("direct = %d, want 1", resp.RecordsRemoved)
	}
	if _, err := svc.Recall(ctx, &lobslawv1.RecallRequest{Id: "old-1"}); err == nil {
		t.Error("old-1 should have been forgotten")
	}
	if _, err := svc.Recall(ctx, &lobslawv1.RecallRequest{Id: "new-1"}); err != nil {
		t.Errorf("new-1 should survive: %v", err)
	}
}

func TestForgetCascadesToConsolidations(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	ctx := context.Background()

	// Two source records + one consolidated record referencing both.
	for _, rec := range []*lobslawv1.VectorRecord{
		{Id: "src-a", Embedding: []float32{1, 0}, Text: "medical record A"},
		{Id: "src-b", Embedding: []float32{0, 1}, Text: "medical record B"},
		{
			Id:        "consolidated",
			Embedding: []float32{0.7, 0.7},
			Text:      "patient medical summary",
			SourceIds: []string{"src-a", "src-b"},
		},
	} {
		if _, err := svc.Store(ctx, &lobslawv1.StoreRequest{Record: rec}); err != nil {
			t.Fatal(err)
		}
	}

	resp, err := svc.Forget(ctx, &lobslawv1.ForgetRequest{Query: "medical record"})
	if err != nil {
		t.Fatalf("Forget: %v", err)
	}
	if resp.RecordsRemoved != 2 {
		t.Errorf("direct = %d, want 2", resp.RecordsRemoved)
	}
	if resp.ConsolidationsReforged != 1 {
		t.Errorf("cascaded = %d, want 1", resp.ConsolidationsReforged)
	}

	// Consolidated record must also be gone — aggressive-forget semantics.
	if _, err := svc.Recall(ctx, &lobslawv1.RecallRequest{Id: "consolidated"}); err == nil {
		t.Error("consolidated record should have been cascaded away")
	}
}

func TestForgetPartialCascadeStillSweeps(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	ctx := context.Background()

	// Consolidation references three sources; only one matches the query.
	// Aggressive-forget: consolidation still swept.
	for _, rec := range []*lobslawv1.VectorRecord{
		{Id: "src-a", Embedding: []float32{1, 0, 0}, Text: "bank statement"},
		{Id: "src-b", Embedding: []float32{0, 1, 0}, Text: "grocery receipt"},
		{Id: "src-c", Embedding: []float32{0, 0, 1}, Text: "birthday card"},
		{
			Id:        "consolidated",
			Embedding: []float32{0.5, 0.5, 0.5},
			Text:      "financial summary",
			SourceIds: []string{"src-a", "src-b", "src-c"},
		},
	} {
		if _, err := svc.Store(ctx, &lobslawv1.StoreRequest{Record: rec}); err != nil {
			t.Fatal(err)
		}
	}

	resp, err := svc.Forget(ctx, &lobslawv1.ForgetRequest{Query: "bank"})
	if err != nil {
		t.Fatalf("Forget: %v", err)
	}
	if resp.RecordsRemoved != 1 {
		t.Errorf("direct = %d, want 1", resp.RecordsRemoved)
	}
	if resp.ConsolidationsReforged != 1 {
		t.Errorf("cascaded = %d, want 1", resp.ConsolidationsReforged)
	}

	// src-b and src-c survive; consolidation swept.
	for _, id := range []string{"src-b", "src-c"} {
		if _, err := svc.Recall(ctx, &lobslawv1.RecallRequest{Id: id}); err != nil {
			t.Errorf("%s should survive partial cascade: %v", id, err)
		}
	}
	if _, err := svc.Recall(ctx, &lobslawv1.RecallRequest{Id: "consolidated"}); err == nil {
		t.Error("consolidation should have been swept even on partial source match")
	}
}

func TestForgetByTags(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	ctx := context.Background()

	// Use EpisodicAdd for tag-based matching (VectorRecord uses metadata).
	for _, rec := range []*lobslawv1.EpisodicRecord{
		{Owner: "user:test", Id: "e-1", Event: "saw Dr Smith", Tags: []string{"medical", "appointment"}},
		{Owner: "user:test", Id: "e-2", Event: "made coffee", Tags: []string{"routine"}},
	} {
		if _, err := svc.EpisodicAdd(ctx, &lobslawv1.EpisodicAddRequest{Record: rec}); err != nil {
			t.Fatal(err)
		}
	}

	resp, err := svc.Forget(ctx, &lobslawv1.ForgetRequest{Tags: []string{"medical"}})
	if err != nil {
		t.Fatalf("Forget: %v", err)
	}
	if resp.RecordsRemoved != 1 {
		t.Errorf("direct = %d, want 1", resp.RecordsRemoved)
	}

	// e-2 should survive; VectorRecord.Recall on episodic ids returns NotFound
	// but we can verify via the store.
	if _, err := svc.store.Get(BucketEpisodicRecords, "e-1"); err == nil {
		t.Error("e-1 should have been forgotten")
	}
	if _, err := svc.store.Get(BucketEpisodicRecords, "e-2"); err != nil {
		t.Errorf("e-2 should survive: %v", err)
	}
}
