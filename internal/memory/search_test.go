package memory

import (
	"context"
	"errors"
	"fmt"
	"math"
	"testing"

	"google.golang.org/protobuf/proto"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestDotAndNormLengths(t *testing.T) {
	for _, n := range []int{0, 1, 7, 8, 9, 15, 16, 17, 768, 1536} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			a, b := make([]float32, n), make([]float32, n)
			var wantDot, squares float64
			for i := range a {
				a[i] = float32(i%7 - 3)
				b[i] = float32(i%5 - 2)
				wantDot += float64(a[i]) * float64(b[i])
				squares += float64(a[i]) * float64(a[i])
			}
			if got := dot(a, b); got != float32(wantDot) {
				t.Errorf("dot = %v, want %v", got, wantDot)
			}
			if got, want := norm(a), float32(math.Sqrt(squares)); got != want {
				t.Errorf("norm = %v, want %v", got, want)
			}
			if got := norm(make([]float32, n)); got != 0 {
				t.Errorf("zero norm = %v, want 0", got)
			}
		})
	}
}

func TestDotPreservesSmallTerms(t *testing.T) {
	a := []float32{1e8, 1, 1, 1, 1, 1, 1, 1, -1e8}
	b := []float32{1, 1, 1, 1, 1, 1, 1, 1, 1}
	if got := dot(a, b); got != 7 {
		t.Errorf("dot = %v, want 7", got)
	}
}

func TestNormPreservesSmallTerms(t *testing.T) {
	v := []float32{4096, 1, 1, 1, 1, 1, 0, 0}
	want := float32(math.Sqrt(4096*4096 + 5))
	if got := norm(v); got != want {
		t.Errorf("norm = %v, want %v", got, want)
	}
}

// seedVector puts a VectorRecord into the store under the given id.
// retention is the user-facing string ("session"/"episodic"/
// "long-term"/""); converted to the proto enum on write.
func seedVector(t *testing.T, s *Store, id string, embedding []float32, scope, retention string) {
	t.Helper()
	r, err := types.ParseRetention(retention)
	if err != nil {
		t.Fatalf("seedVector: bad retention %q: %v", retention, err)
	}
	rec := &lobslawv1.VectorRecord{
		Id:        id,
		Embedding: embedding,
		Scope:     scope,
		Retention: r,
	}
	raw, err := proto.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(BucketVectorRecords, id, raw); err != nil {
		t.Fatal(err)
	}
}

func TestVectorSearchRanksBySimilarity(t *testing.T) {
	t.Parallel()
	s, _ := newTestStore(t)

	// Three vectors: one aligned with query, one orthogonal, one opposite.
	query := []float32{1, 0, 0}
	seedVector(t, s, "aligned", []float32{1, 0, 0}, "", "")
	seedVector(t, s, "orthogonal", []float32{0, 1, 0}, "", "")
	seedVector(t, s, "opposite", []float32{-1, 0, 0}, "", "")

	hits, err := vectorSearch(t.Context(), s, query, 10, Everyone(), "", lobslawv1.Retention_RETENTION_UNSPECIFIED)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 3 {
		t.Fatalf("got %d hits, want 3", len(hits))
	}
	order := []string{hits[0].record.Id, hits[1].record.Id, hits[2].record.Id}
	want := []string{"aligned", "orthogonal", "opposite"}
	for i := range want {
		if order[i] != want[i] {
			t.Errorf("order[%d] = %q, want %q (full order: %v)", i, order[i], want[i], order)
		}
	}

	if math.Abs(float64(hits[0].score)-1.0) > 1e-5 {
		t.Errorf("aligned score = %v, want ~1.0", hits[0].score)
	}
}

func TestVectorSearchLimit(t *testing.T) {
	t.Parallel()
	s, _ := newTestStore(t)
	for i := range 20 {
		id := "v-" + string(rune('a'+i))
		seedVector(t, s, id, []float32{float32(i), 1, 0}, "", "")
	}
	hits, err := vectorSearch(t.Context(), s, []float32{1, 1, 0}, 5, Everyone(), "", lobslawv1.Retention_RETENTION_UNSPECIFIED)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 5 {
		t.Errorf("got %d hits, want 5", len(hits))
	}
}

func TestVectorSearchScopeFilter(t *testing.T) {
	t.Parallel()
	s, _ := newTestStore(t)
	seedVector(t, s, "public-1", []float32{1, 0, 0}, "public", "episodic")
	seedVector(t, s, "private-1", []float32{1, 0, 0}, "private", "episodic")
	seedVector(t, s, "public-2", []float32{0.9, 0.1, 0}, "public", "episodic")

	hits, err := vectorSearch(t.Context(), s, []float32{1, 0, 0}, 10, Everyone(), "public", lobslawv1.Retention_RETENTION_UNSPECIFIED)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Fatalf("got %d hits, want 2 (scope=public only)", len(hits))
	}
	for _, h := range hits {
		if h.record.Scope != "public" {
			t.Errorf("leaked %q (scope=%q)", h.record.Id, h.record.Scope)
		}
	}
}

func TestVectorSearchRetentionFilter(t *testing.T) {
	t.Parallel()
	s, _ := newTestStore(t)
	seedVector(t, s, "ep-1", []float32{1, 0, 0}, "", "episodic")
	seedVector(t, s, "lt-1", []float32{1, 0, 0}, "", "long-term")

	hits, err := vectorSearch(t.Context(), s, []float32{1, 0, 0}, 10, Everyone(), "", lobslawv1.Retention_RETENTION_LONG_TERM)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].record.Id != "lt-1" {
		t.Errorf("unexpected hits: %v", hits)
	}
}

func TestVectorSearchSkipsDimensionMismatch(t *testing.T) {
	t.Parallel()
	s, _ := newTestStore(t)
	seedVector(t, s, "dim3", []float32{1, 0, 0}, "", "")
	seedVector(t, s, "dim4", []float32{1, 0, 0, 0}, "", "")

	hits, err := vectorSearch(t.Context(), s, []float32{1, 0, 0}, 10, Everyone(), "", lobslawv1.Retention_RETENTION_UNSPECIFIED)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].record.Id != "dim3" {
		t.Errorf("dimension mismatch not skipped: %v", hits)
	}
}

func TestVectorSearchEmptyQueryRejected(t *testing.T) {
	t.Parallel()
	s, _ := newTestStore(t)
	if _, err := vectorSearch(t.Context(), s, nil, 10, Everyone(), "", lobslawv1.Retention_RETENTION_UNSPECIFIED); err == nil {
		t.Error("empty query should error")
	}
}

func TestVectorSearchZeroNormQueryRejected(t *testing.T) {
	t.Parallel()
	s, _ := newTestStore(t)
	if _, err := vectorSearch(t.Context(), s, []float32{0, 0, 0}, 10, Everyone(), "", lobslawv1.Retention_RETENTION_UNSPECIFIED); err == nil {
		t.Error("zero-norm query should error")
	}
}

// #476. An abandoned search stops, whether the cancellation lands during the scan or before hydration.
func TestVectorSearchStopsWhenTheCallerGivesUp(t *testing.T) {
	t.Parallel()
	for _, n := range []int{3, 3 * searchCancelCheckInterval} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			t.Parallel()
			s, _ := newTestStore(t)
			for i := range n {
				seedVector(t, s, fmt.Sprintf("v%04d", i), []float32{1, float32(i), 0}, "", "")
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if hits, err := vectorSearch(ctx, s, []float32{1, 0, 0}, 10, Everyone(), "", lobslawv1.Retention_RETENTION_UNSPECIFIED); !errors.Is(err, context.Canceled) {
				t.Fatalf("search after cancellation returned %d hits, err %v; want context.Canceled", len(hits), err)
			}
		})
	}
}

// #501 review: a cancelled search with nothing to scan, or nothing surviving the filters, still reports the cancellation.
func TestVectorSearchReportsCancellationWithNoCandidates(t *testing.T) {
	t.Parallel()
	for name, seed := range map[string]bool{"empty store": false, "everything filtered": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, _ := newTestStore(t)
			if seed {
				seedVector(t, s, "other-width", []float32{1, 0}, "", "")
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := vectorSearch(ctx, s, []float32{1, 0, 0}, 10, Everyone(), "", lobslawv1.Retention_RETENTION_UNSPECIFIED); !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v; want context.Canceled", err)
			}
		})
	}
}
