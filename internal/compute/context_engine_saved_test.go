package compute

import (
	"slices"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestSavedMemoryRecallExcludesTranscript(t *testing.T) {
	t.Parallel()
	store := newMemoryStoreForTest(t)
	for _, id := range []string{"chat", "fact"} {
		retention := pb.Retention_RETENTION_LONG_TERM
		if id == "chat" {
			retention = pb.Retention_RETENTION_SESSION
		}
		seedEpisodic(t, store, &pb.EpisodicRecord{Id: id, Event: "favourite biscuit custard cream", Retention: retention, Owner: "user:alice", Visibility: pb.Visibility_VISIBILITY_PRIVATE})
		seedVector(t, store, &pb.VectorRecord{Id: "v-" + id, Text: "favourite biscuit custard cream", Embedding: []float32{1, 0}, SourceIds: []string{id}, Retention: retention, Owner: "user:alice", Visibility: pb.Visibility_VISIBILITY_PRIVATE})
	}
	for _, semantic := range []bool{false, true} {
		t.Run(map[bool]string{false: "lexical", true: "semantic"}[semantic], func(t *testing.T) {
			var embedder EmbeddingProvider
			if semantic {
				embedder = fixedEmbedder{}
			}
			engine := NewContextEngine(ContextEngineConfig{Store: store, Embedder: embedder})
			got := engine.Assemble(operatorTurn(t.Context()), "favourite biscuit custard cream")
			if slices.Contains(got.RecallIDs, "chat") || !slices.Contains(got.RecallIDs, "fact") {
				t.Fatalf("saved recall: %+v", got.RecallIDs)
			}
			hits, err := SearchMemories(t.Context(), store, embedder, memory.For(identity.User("alice")), "favourite biscuit custard cream", "", 1)
			if err != nil || len(hits.Hits) != 1 || hits.Hits[0].Record.Id != "fact" {
				t.Fatalf("saved search: %+v %v", hits, err)
			}
		})
	}
}
