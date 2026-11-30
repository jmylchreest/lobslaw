package compute

import (
	"fmt"
	"math/rand"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// BenchmarkRankMemoryHits measures fusion, decay and MMR over two
// strategy lists as memory_search produces them, half the lexical list
// overlapping the semantic one.
func BenchmarkRankMemoryHits(b *testing.B) {
	const dim = 384
	rng := rand.New(rand.NewSource(42))
	for _, limit := range []int{DefaultMaxRecall, 20} {
		depth := limit * recallOverfetchFactor
		semantic := make([]MemoryHit, depth)
		lexical := make([]MemoryHit, depth)
		for i := range depth {
			vec := make([]float32, dim)
			for j := range vec {
				vec[j] = rng.Float32()*2 - 1
			}
			rec := &lobslawv1.EpisodicRecord{
				Id:        fmt.Sprintf("s%03d", i),
				Timestamp: timestamppb.New(rankingNow.Add(-time.Duration(i) * 24 * time.Hour)),
			}
			sim := 1 - float32(i)/float32(depth)
			semantic[i] = MemoryHit{Record: rec, Similarity: sim, relevance: sim, vector: vec}
			lexical[i] = MemoryHit{Record: &lobslawv1.EpisodicRecord{Id: fmt.Sprintf("l%03d", i)}, relevance: 0.5}
			if i%2 == 0 {
				lexical[i] = MemoryHit{Record: rec, relevance: 1}
			}
		}
		b.Run(fmt.Sprintf("limit=%d", limit), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				rankMemoryHits(rankingNow, limit, semantic, lexical)
			}
		})
	}
}
