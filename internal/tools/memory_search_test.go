package tools

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/compute"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// failingEmbedder cannot embed a query, as during a provider outage.
type failingEmbedder struct{ fixedEmbedder }

func (failingEmbedder) EmbedQuery(context.Context, string) ([]float32, error) {
	return nil, errors.New("provider unavailable")
}

// strategy reports which lists ranked the result, so the fused name appears only when both did.
func TestMemorySearchStrategyNamesTheFusion(t *testing.T) {
	t.Parallel()
	store := newMemoryStoreForTest(t)
	seedEpisodic(t, store, &lobslawv1.EpisodicRecord{
		Id: "e1", Event: "the sourdough starter is fed on tuesdays", Importance: 5, Timestamp: timestamppb.Now(),
	})
	seedVector(t, store, &lobslawv1.VectorRecord{
		Id: "v1", Embedding: []float32{1, 0}, SourceIds: []string{"e1"},
		Owner: "user:alice", Visibility: lobslawv1.Visibility_VISIBILITY_PRIVATE,
	})
	for _, tc := range []struct {
		name     string
		embedder compute.EmbeddingProvider
		query    string
		want     string
	}{
		{"both lists contribute", fixedEmbedder{}, "sourdough", compute.StrategyFused},
		{"no term matches", fixedEmbedder{}, "bread", compute.StrategySemantic},
		{"no embedder", nil, "sourdough", compute.StrategyLexical},
		{"embedding fails", failingEmbedder{}, "sourdough", "substring_fallback"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := NewBuiltins()
			if err := RegisterMemoryBuiltins(b, MemoryConfig{Store: store, Raft: &fakeApplier{}, Embedder: tc.embedder}); err != nil {
				t.Fatal(err)
			}
			fn, _ := b.Get("memory_search")
			out, _, err := fn(memTurn(), map[string]string{"query": tc.query})
			if err != nil {
				t.Fatal(err)
			}
			var payload struct {
				Strategy string           `json:"strategy"`
				Results  []map[string]any `json:"results"`
			}
			if err := json.Unmarshal(out, &payload); err != nil {
				t.Fatal(err)
			}
			if payload.Strategy != tc.want || len(payload.Results) != 1 || payload.Results[0]["id"] != "e1" {
				t.Errorf("strategy %q with %v, want %q with e1", payload.Strategy, payload.Results, tc.want)
			}
		})
	}
}
