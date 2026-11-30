package memory

import (
	"math"
	"slices"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// Ranking stages shared by memory_search, passive recall and transcript
// search. Each runs over a result list a search already produced.
const (
	// rrfK damps the gap between adjacent ranks; 60 is the canonical value.
	rrfK = 60

	// MMRLambda weights relevance against novelty when every candidate has a vector to compare.
	MMRLambda float32 = 0.7

	// NearDuplicatesOnly turns novelty off, leaving only the near-duplicate demotion.
	NearDuplicatesOnly float32 = 1

	// nearDuplicateSimilarity is the cosine at which Dream calls two records near-duplicates.
	nearDuplicateSimilarity float32 = mergeMinSimilarity
)

// Recency weighting for ranking.
//
// Deliberately gentler than consolidation's kernel, because the two
// answer different questions. Dream asks "should this be pruned",
// where a 14-day half-life is right. Recall asks "which of these is
// more likely what they mean now", and a fact from last month is not
// half as relevant as one from this week.
const (
	// recencyHalfLife is when recency has cost a record half of what
	// it can cost. Ninety days: long enough that a fact stated once
	// last season still competes, short enough that this week's
	// version of a changed fact wins.
	recencyHalfLife = 90 * 24 * time.Hour

	// recencyFloor is the share of its score the oldest record keeps.
	//
	// Without a floor this is not weighting, it is deletion: at any
	// half-life, exp decay takes a year-old record to a rounding
	// error and "the user lives in Leeds", said once and still true,
	// stops being recallable. Recency should break ties and tilt the
	// ordering. It should never overrule relevance outright, because
	// the model asking about someone's home city wants the answer
	// whenever it was learned.
	recencyFloor = 0.5
)

// RecencyWeight returns a multiplier in [recencyFloor, 1].
//
// An undated record scores 1 rather than the floor. Age unknown is not
// age proven — penalising it would quietly demote every record written
// before timestamps, and a missing field is a gap in what we know
// rather than evidence about the record.
func RecencyWeight(ts *timestamppb.Timestamp, now time.Time) float32 {
	if ts == nil {
		return 1
	}
	// A clock skew between nodes must not make a record score
	// above a fresh one.
	age := max(now.Sub(ts.AsTime()), 0)
	decay := math.Exp(-math.Ln2 * age.Seconds() / recencyHalfLife.Seconds())
	return float32(recencyFloor + (1-recencyFloor)*decay)
}

// EpisodicRecency is RecencyWeight with long-term records exempt, because they are kept precisely for not going stale.
func EpisodicRecency(rec *lobslawv1.EpisodicRecord, now time.Time) float32 {
	if rec.GetRetention() == lobslawv1.Retention_RETENTION_LONG_TERM {
		return 1
	}
	return RecencyWeight(rec.GetTimestamp(), now)
}

// Fused is one item after reciprocal rank fusion.
type Fused[T any] struct {
	Item  T
	Score float32
}

// FuseRanks merges best-first lists by reciprocal rank fusion, Σ 1/(k+rank).
// Ranks need no shared scale, so cosine and match counts combine without
// calibration. Each list holds a key at most once; an item in several keeps
// the first list's copy, and output follows first appearance.
func FuseRanks[T any, K comparable](key func(T) K, lists ...[]T) []Fused[T] {
	n := 0
	for _, list := range lists {
		n += len(list)
	}
	out := make([]Fused[T], 0, n)
	at := make(map[K]int, n)
	for _, list := range lists {
		for rank, item := range list {
			k, score := key(item), 1/float32(rrfK+rank+1)
			if i, ok := at[k]; ok {
				out[i].Score += score
				continue
			}
			at[k] = len(out)
			out = append(out, Fused[T]{Item: item, Score: score})
		}
	}
	return out
}

// mmrState is one candidate's norm and its highest similarity to anything already chosen.
type mmrState struct {
	norm       float32
	redundancy float32
}

// Diversify reorders items so each of the first k is the candidate with
// the best maximal marginal relevance: lambda·relevance −
// (1−lambda)·similarity to those already chosen. A near-duplicate of a
// chosen item goes behind every candidate that is not one, so top-k holds
// two views of one memory only when nothing else is left. vector returns
// an embedding the search already decoded; nil means unknown, never similar.
// Ties keep input order, so a sorted input gives a deterministic result.
func Diversify[T any](items []T, k int, lambda float32, score func(T) float32, vector func(T) []float32) {
	k = min(k, len(items))
	var top float32
	for _, it := range items {
		top = max(top, score(it))
	}
	if k == 0 || top <= 0 {
		return
	}
	state := make([]mmrState, len(items))
	for i, it := range items {
		state[i].norm = norm(vector(it))
	}
	marginal := func(i int) float32 {
		return lambda*score(items[i])/top - (1-lambda)*state[i].redundancy
	}
	for pos := range k {
		pick := pos
		for i := pos + 1; i < len(items); i++ {
			iDup := state[i].redundancy >= nearDuplicateSimilarity
			pickDup := state[pick].redundancy >= nearDuplicateSimilarity
			if !iDup && pickDup || iDup == pickDup && marginal(i) > marginal(pick) {
				pick = i
			}
		}
		// Rotated rather than swapped, so the candidates left behind keep their input order.
		item, st := items[pick], state[pick]
		copy(items[pos+1:pick+1], items[pos:pick])
		copy(state[pos+1:pick+1], state[pos:pick])
		items[pos], state[pos] = item, st
		if pos == k-1 {
			break
		}
		chosen := vector(items[pos])
		for i := pos + 1; i < len(items); i++ {
			state[i].redundancy = max(state[i].redundancy, cosine32(chosen, state[pos].norm, vector(items[i]), state[i].norm))
		}
	}
}

// cosine32 is cosine similarity from precomputed norms; 0 when either side is missing or the widths differ.
func cosine32(a []float32, na float32, b []float32, nb float32) float32 {
	if len(a) == 0 || len(a) != len(b) || na == 0 || nb == 0 {
		return 0
	}
	return dot(a, b) / (na * nb)
}

// rankedSlot returns where v belongs in s, which is sorted by compare and capped at limit, or -1 when it misses the cut.
func rankedSlot[T any](s []T, limit int, v T, compare func(T, T) int) int {
	at, _ := slices.BinarySearchFunc(s, v, compare)
	if at >= limit {
		return -1
	}
	return at
}

// insertRanked puts v at the slot rankedSlot chose, dropping the last element when s is already full.
func insertRanked[T any](s []T, limit, slot int, v T) []T {
	if len(s) == limit {
		s = s[:limit-1]
	}
	return slices.Insert(s, slot, v)
}
