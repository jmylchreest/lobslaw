package compute

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"

	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/memory"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// memory_search strategy names. The fused name appears only when both
// lists contributed, so it says what actually ranked the result.
const (
	StrategyNone     = "none"
	StrategySemantic = "semantic"
	StrategyLexical  = "tokenised-substring"
	StrategyFused    = "rrf(semantic+tokenised-substring)"
	StrategyFallback = "substring_fallback"
)

// MemoryHit is one episodic record a memory_search strategy found.
type MemoryHit struct {
	Record *lobslawv1.EpisodicRecord
	// Similarity is the cosine the semantic strategy found it at; 0 when only lexical did.
	Similarity float32
	// relevance is the strategy's own score, cosine or share of terms matched.
	relevance float32
	// vector is the embedding the vector search already decoded, reused by diversification.
	vector []float32
}

// MemorySearch is a ranked memory_search result.
type MemorySearch struct {
	Hits     []MemoryHit
	Strategy string
	// SemanticFailed is why the semantic list is missing when an embedder was configured.
	SemanticFailed error
	// LexicalFailed is why the lexical list is missing while the semantic one answered.
	LexicalFailed error
}

// SearchMemories runs memory_search's two strategies concurrently and
// ranks what they return. embedder may be nil. Either strategy failing
// degrades to the other, recorded on the result; only both failing, or
// cancellation, is an error.
func SearchMemories(ctx context.Context, store *memory.Store, embedder EmbeddingProvider, audience memory.Audience, query, tagFilter string, limit int) (MemorySearch, error) {
	audience = audience.WithoutTranscripts()
	// Each list runs deeper than limit, so a hit one strategy ranks low can still win on fusion.
	depth := overfetch(limit)
	var semantic, lexical []MemoryHit
	var semanticErr, lexicalErr error
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() (err error) {
		lexical, err = lexicalMemoryHits(gctx, store, audience, query, tagFilter, depth)
		return degrade(gctx, err, &lexicalErr)
	})
	if embedder != nil {
		g.Go(func() error {
			vec, err := embedder.EmbedQuery(gctx, query)
			if err == nil {
				semantic, err = semanticMemoryHits(gctx, store, audience, vec, tagFilter, depth)
			}
			return degrade(gctx, err, &semanticErr)
		})
	}
	if err := g.Wait(); err != nil {
		return MemorySearch{}, err
	}
	// Without a semantic list to fall back on, a lexical failure is the answer.
	if lexicalErr != nil && (embedder == nil || semanticErr != nil) {
		return MemorySearch{}, errors.Join(semanticErr, lexicalErr)
	}
	hits, strategy := rankMemoryHits(time.Now(), limit, semantic, lexical)
	if semanticErr != nil && len(lexical) > 0 {
		strategy = StrategyFallback
	}
	return MemorySearch{Hits: hits, Strategy: strategy, SemanticFailed: semanticErr, LexicalFailed: lexicalErr}, nil
}

// degrade records a strategy's own failure in into so the other can still answer; cancellation stays an error.
func degrade(ctx context.Context, err error, into *error) error {
	if err == nil || ctx.Err() != nil {
		return err
	}
	*into = err
	return nil
}

// overfetch widens n by recallOverfetchFactor, saturating so a caller's huge limit cannot wrap negative.
func overfetch(n int) int {
	if n > math.MaxInt/recallOverfetchFactor {
		return math.MaxInt
	}
	return n * recallOverfetchFactor
}

// semanticMemoryHits dereferences vector hits to the readable episodic records they index, in rank order.
func semanticMemoryHits(ctx context.Context, store *memory.Store, audience memory.Audience, queryVec []float32, tagFilter string, limit int) ([]MemoryHit, error) {
	hits, err := memory.VectorSearch(ctx, store, queryVec, limit, audience, "", lobslawv1.Retention_RETENTION_UNSPECIFIED)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(hits))
	out := make([]MemoryHit, 0, len(hits))
collect:
	for _, h := range hits {
		for _, sid := range h.Record().SourceIds {
			if len(out) >= limit {
				break collect
			}
			if seen[sid] {
				continue
			}
			seen[sid] = true
			raw, err := store.Get(memory.BucketEpisodicRecords, sid)
			if err != nil {
				continue
			}
			epi := &lobslawv1.EpisodicRecord{}
			if err := proto.Unmarshal(raw, epi); err != nil {
				continue
			}
			// Re-checked rather than inherited from the vector that
			// pointed here. A legacy or shared vector can carry
			// SourceIds into a private episodic record, and hydration
			// would then hand over the text the vector only indexed.
			if !audience.AllowsEpisodic(epi) {
				continue
			}
			if tagFilter != "" && !slices.Contains(epi.Tags, tagFilter) {
				continue
			}
			out = append(out, MemoryHit{Record: epi, Similarity: h.Score(), relevance: h.Score(), vector: h.Record().Embedding})
		}
	}
	return out, nil
}

// lexicalMemoryHits is the tokenised-substring strategy.
func lexicalMemoryHits(ctx context.Context, store *memory.Store, audience memory.Audience, query, tagFilter string, limit int) ([]MemoryHit, error) {
	terms := memory.TokeniseQuery(query)
	hits, err := memory.LexicalSearch(ctx, store, terms, limit, audience, tagFilter)
	if err != nil {
		return nil, err
	}
	out := make([]MemoryHit, len(hits))
	for i, h := range hits {
		out[i] = MemoryHit{Record: h.Record, relevance: float32(h.Matches) / float32(len(terms))}
	}
	return out, nil
}

// rankMemoryHits decays each list's own scores and re-sorts it, fuses the
// lists by rank, demotes near-duplicates, and keeps limit. Decay runs
// before fusion because adjacent fused ranks differ by under 2%, far less
// than the recency multiplier's range, so decaying fused scores would let
// age overrule relevance. It reorders the lists it is given.
func rankMemoryHits(now time.Time, limit int, semantic, lexical []MemoryHit) ([]MemoryHit, string) {
	decayRank(semantic, now)
	decayRank(lexical, now)
	fused := memory.FuseRanks(func(h MemoryHit) string { return h.Record.Id }, semantic, lexical)
	slices.SortFunc(fused, func(a, b memory.Fused[MemoryHit]) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), strings.Compare(a.Item.Record.Id, b.Item.Record.Id))
	})
	// Novelty off: lexical-only hits have no vector, so graded similarity would only ever penalise semantic ones.
	memory.Diversify(fused, limit, memory.NearDuplicatesOnly,
		func(f memory.Fused[MemoryHit]) float32 { return f.Score },
		func(f memory.Fused[MemoryHit]) []float32 { return f.Item.vector })
	out := make([]MemoryHit, min(limit, len(fused)))
	for i := range out {
		out[i] = fused[i].Item
	}
	return out, memoryStrategy(semantic, lexical)
}

// decayRank orders a strategy list by its own score weighted by age, keeping the strategy's order on ties.
func decayRank(hits []MemoryHit, now time.Time) {
	weighted := func(h MemoryHit) float32 { return h.relevance * memory.EpisodicRecency(h.Record, now) }
	slices.SortStableFunc(hits, func(a, b MemoryHit) int { return cmp.Compare(weighted(b), weighted(a)) })
}

// memoryStrategy names the lists that contributed.
func memoryStrategy(semantic, lexical []MemoryHit) string {
	switch {
	case len(semantic) > 0 && len(lexical) > 0:
		return StrategyFused
	case len(semantic) > 0:
		return StrategySemantic
	case len(lexical) > 0:
		return StrategyLexical
	}
	return StrategyNone
}

// MemorySearchPayload renders a ranked search as the memory_search tool result.
func MemorySearchPayload(query string, search MemorySearch) ([]byte, error) {
	results := make([]map[string]any, len(search.Hits))
	for i, h := range search.Hits {
		results[i] = EpisodicToMap(h.Record, h.Similarity)
	}
	payload := map[string]any{
		"query":    query,
		"results":  results,
		"strategy": search.Strategy,
	}
	// Tells the operator in logs, and the model, why recall may be less specific.
	if search.SemanticFailed != nil {
		payload["embedding_failed"] = search.SemanticFailed.Error()
	}
	if search.LexicalFailed != nil {
		payload["lexical_failed"] = search.LexicalFailed.Error()
	}
	return json.Marshal(payload)
}

// RunMemorySearch runs memory_search and renders its result. With a nil
// embedder it is the tokenised-substring strategy alone, which rescues
// the common case where the user's phrasing doesn't literally contain
// the stored phrase — "where do I live" finds "User lives in Yorkshire"
// on the word "live" alone.
func RunMemorySearch(ctx context.Context, store *memory.Store, embedder EmbeddingProvider, audience memory.Audience, query, tagFilter string, limit int) ([]byte, int, error) {
	search, err := SearchMemories(ctx, store, embedder, audience, query, tagFilter, limit)
	if err != nil {
		return nil, 1, fmt.Errorf("memory_search: %w", err)
	}
	for _, hit := range search.Hits {
		turn.IncludeExposure(ctx, hit.Record.UntrustedExposure)
		turn.IncludeProvenance(ctx, hit.Record.ConnectorProvenance)
	}
	payload, err := MemorySearchPayload(query, search)
	if err != nil {
		return nil, 1, err
	}
	return payload, 0, nil
}

func EpisodicToMap(rec *lobslawv1.EpisodicRecord, score float32) map[string]any {
	entry := map[string]any{
		"id":         rec.Id,
		"event":      rec.Event,
		"context":    rec.Context,
		"importance": rec.Importance,
		"tags":       rec.Tags,
	}
	if rec.Timestamp != nil {
		entry["timestamp"] = rec.Timestamp.AsTime().Format(time.RFC3339)
	}
	if score != 0 {
		entry["score"] = score
	}
	return entry
}
