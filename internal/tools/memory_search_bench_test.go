package tools

import (
	"context"
	"fmt"
	"math/rand"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// benchSearchDim is the default builtin model's width (all-MiniLM-L6-v2).
const benchSearchDim = 384

// queryEmbedder returns one fixed query vector.
type queryEmbedder struct{ vec []float32 }

func (q queryEmbedder) Embed(context.Context, string) ([]float32, error)      { return q.vec, nil }
func (q queryEmbedder) EmbedQuery(context.Context, string) ([]float32, error) { return q.vec, nil }
func (q queryEmbedder) Dimensions() int                                       { return len(q.vec) }
func (q queryEmbedder) Model() string                                         { return "bench" }
func (q queryEmbedder) EmbedBatch(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = q.vec
	}
	return out, nil
}

func benchVec(rng *rand.Rand) []float32 {
	v := make([]float32, benchSearchDim)
	for i := range v {
		v[i] = rng.Float32()*2 - 1
	}
	return v
}

// seedSearchCorpus writes n episodic records, each with the vector that
// indexes it; one in ten mentions the query term.
func seedSearchCorpus(b *testing.B, n int) *memory.Store {
	b.Helper()
	key, err := crypto.GenerateKey()
	if err != nil {
		b.Fatal(err)
	}
	store, err := memory.OpenStore(filepath.Join(b.TempDir(), "state.db"), key)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = store.Close() })
	rng := rand.New(rand.NewSource(42))
	now := time.Now()
	for i := range n {
		event := "talked about the weather and what to cook for dinner this week"
		if i%10 == 0 {
			event = "the sourdough starter needs feeding every morning before work"
		}
		epi := &lobslawv1.EpisodicRecord{
			Id: fmt.Sprintf("epi-%08d", i), Event: event,
			Context:    "a longer account of the conversation that followed, kept for recall",
			Importance: int32(1 + i%10), Timestamp: timestamppb.New(now.Add(-time.Duration(i) * time.Minute)),
			Retention: lobslawv1.Retention_RETENTION_EPISODIC,
			Owner:     "user:alice", Visibility: lobslawv1.Visibility_VISIBILITY_PRIVATE,
		}
		raw, err := proto.Marshal(epi)
		if err != nil {
			b.Fatal(err)
		}
		if err := store.Put(memory.BucketEpisodicRecords, epi.Id, raw); err != nil {
			b.Fatal(err)
		}
		vec := &lobslawv1.VectorRecord{
			Id: "vec-" + epi.Id, Embedding: benchVec(rng), Text: event, SourceIds: []string{epi.Id},
			Retention: epi.Retention, Owner: epi.Owner, Visibility: epi.Visibility,
		}
		raw, err = proto.Marshal(vec)
		if err != nil {
			b.Fatal(err)
		}
		if err := store.Put(memory.BucketVectorRecords, vec.Id, raw); err != nil {
			b.Fatal(err)
		}
	}
	return store
}

// BenchmarkMemorySearch measures the memory_search tool end to end, with and
// without an embedder.
func BenchmarkMemorySearch(b *testing.B) {
	for _, n := range []int{1_000, 10_000} {
		store := seedSearchCorpus(b, n)
		embedder := queryEmbedder{vec: benchVec(rand.New(rand.NewSource(7)))}
		for _, mode := range []struct {
			name     string
			embedder bool
		}{{"semantic", true}, {"lexical", false}} {
			b.Run(fmt.Sprintf("%s/N=%d", mode.name, n), func(b *testing.B) {
				var cfg MemoryConfig
				cfg.Store, cfg.Raft = store, &fakeApplier{}
				if mode.embedder {
					cfg.Embedder = embedder
				}
				bs := NewBuiltins()
				if err := RegisterMemoryBuiltins(bs, cfg); err != nil {
					b.Fatal(err)
				}
				fn, _ := bs.Get("memory_search")
				ctx := memTurn()
				b.ReportAllocs()
				for b.Loop() {
					if _, _, err := fn(ctx, map[string]string{"query": "sourdough starter"}); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
