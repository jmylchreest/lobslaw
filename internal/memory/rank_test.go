package memory

import (
	"math"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// Recency has to change the order, or it is decoration.
//
// Ranking was pure similarity: a three-year-old fact and a
// three-minute-old one competed on wording alone, and the sort's
// timestamp tie-break never fired because cosine floats do not tie.
func TestRecencyBreaksATieSimilarityCannot(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	old := RecencyWeight(timestamppb.New(now.Add(-2*365*24*time.Hour)), now)
	fresh := RecencyWeight(timestamppb.New(now.Add(-time.Hour)), now)

	if !(fresh > old) {
		t.Errorf("a fresh record weighs %v and a two-year-old one %v; recency changes nothing", fresh, old)
	}
}

// Weighting must not become deletion.
//
// Without a floor, exp decay takes a year-old record to a rounding
// error — "the user lives in Leeds", said once and still true, stops
// being recallable at all. Recency should tilt the ordering, never
// overrule relevance outright.
func TestAnOldMemoryIsDemotedNotErased(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	for _, age := range []time.Duration{
		365 * 24 * time.Hour,
		5 * 365 * 24 * time.Hour,
		50 * 365 * 24 * time.Hour,
	} {
		got := RecencyWeight(timestamppb.New(now.Add(-age)), now)
		if got < recencyFloor {
			t.Errorf("a record aged %v weighs %v, below the floor %v", age, got, recencyFloor)
		}
		// A highly relevant old record must still be able to outrank a
		// barely relevant fresh one.
		oldStrong := 0.9 * got
		freshWeak := 0.4 * RecencyWeight(timestamppb.New(now), now)
		if oldStrong <= freshWeak {
			t.Errorf("aged %v: a strong old match (%v) lost to a weak fresh one (%v); "+
				"recency has overruled relevance", age, oldStrong, freshWeak)
		}
	}
}

// An undated record is not a stale one. Age unknown is not age proven,
// and penalising it would demote every record written before
// timestamps existed.
func TestAnUndatedRecordIsNotPenalised(t *testing.T) {
	t.Parallel()

	if got := RecencyWeight(nil, time.Now()); got != 1 {
		t.Errorf("an undated record weighs %v, want 1", got)
	}
}

// Clock skew between nodes must not let a record score above a fresh
// one by claiming the future.
func TestAFutureTimestampDoesNotOutrankNow(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	future := RecencyWeight(timestamppb.New(now.Add(24*time.Hour)), now)
	present := RecencyWeight(timestamppb.New(now), now)
	if future > present {
		t.Errorf("a record dated in the future weighs %v against %v for now", future, present)
	}
}

// The half-life means what it says: at exactly one, the record has
// given up half of what recency can cost it.
func TestTheHalfLifeIsTheHalfLife(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	got := RecencyWeight(timestamppb.New(now.Add(-recencyHalfLife)), now)
	want := recencyFloor + (1-recencyFloor)*0.5
	if math.Abs(float64(got)-want) > 0.001 {
		t.Errorf("at one half-life the weight is %v, want %v", got, want)
	}
}

// An evergreen record keeps its full score at any age, and Retention alone decides which records are evergreen.
func TestEvergreenRecordDoesNotDecay(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	decade := timestamppb.New(now.Add(-10 * 365 * 24 * time.Hour))
	for _, tc := range []struct {
		name      string
		retention lobslawv1.Retention
		ts        *timestamppb.Timestamp
		want      float32
	}{
		{"long-term is exempt", lobslawv1.Retention_RETENTION_LONG_TERM, decade, 1},
		{"episodic decays to the floor", lobslawv1.Retention_RETENTION_EPISODIC, decade, recencyFloor},
		{"session decays to the floor", lobslawv1.Retention_RETENTION_SESSION, decade, recencyFloor},
		{"undated is not penalised", lobslawv1.Retention_RETENTION_EPISODIC, nil, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := EpisodicRecency(&lobslawv1.EpisodicRecord{Retention: tc.retention, Timestamp: tc.ts}, now)
			if math.Abs(float64(got-tc.want)) > 1e-3 {
				t.Errorf("weight = %v, want %v", got, tc.want)
			}
		})
	}
}

type rankItem struct {
	id    string
	score float32
	vec   []float32
}

func TestFuseRanks(t *testing.T) {
	t.Parallel()
	key := func(it rankItem) string { return it.id }
	rrf := func(rank int) float32 { return 1 / float32(rrfK+rank+1) }
	for _, tc := range []struct {
		name       string
		lists      [][]rankItem
		wantIDs    []string
		wantScores []float32
	}{
		{"no lists", nil, []string{}, []float32{}},
		{"one list keeps its order", [][]rankItem{{{id: "a"}, {id: "b"}}}, []string{"a", "b"}, []float32{rrf(0), rrf(1)}},
		{
			"agreement adds, first appearance orders",
			[][]rankItem{{{id: "a", score: 1}, {id: "b"}}, {{id: "c"}, {id: "a", score: 2}}},
			[]string{"a", "b", "c"},
			[]float32{rrf(0) + rrf(1), rrf(1), rrf(0)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fused := FuseRanks(key, tc.lists...)
			ids, scores := make([]string, len(fused)), make([]float32, len(fused))
			for i, f := range fused {
				ids[i], scores[i] = f.Item.id, f.Score
				if f.Item.id == "a" && f.Item.score == 2 {
					t.Error("an item in two lists kept the second list's copy")
				}
			}
			if !slices.Equal(ids, tc.wantIDs) || !slices.Equal(scores, tc.wantScores) {
				t.Errorf("got %v %v, want %v %v", ids, scores, tc.wantIDs, tc.wantScores)
			}
		})
	}
}

// Top-K must not hold two near-duplicates while a distinct candidate is left over.
func TestDiversifyKeepsNearDuplicatesOutOfTopK(t *testing.T) {
	t.Parallel()
	a := rankItem{"a", 1.0, []float32{1, 0, 0}}
	dup := rankItem{"dup", 0.99, []float32{0.999, 0.04, 0}}
	b := rankItem{"b", 0.5, []float32{0.6, 0.8, 0}}
	far := rankItem{"far", 0.4, []float32{0, 0, 1}}
	unknown := rankItem{"unknown", 0.9, nil}
	twin := rankItem{"twin", 1.0, []float32{0, 1, 0}}
	for _, tc := range []struct {
		name  string
		items []rankItem
		k     int
		want  []string
	}{
		{"a near-duplicate goes behind a distinct candidate", []rankItem{a, dup, b}, 2, []string{"a", "b", "dup"}},
		{"duplicates only when nothing else is left", []rankItem{a, dup}, 2, []string{"a", "dup"}},
		{"novelty outweighs a small relevance gap", []rankItem{a, b, far}, 2, []string{"a", "far", "b"}},
		{"an unknown vector is never similar", []rankItem{a, unknown, b}, 2, []string{"a", "unknown", "b"}},
		{"ties keep input order", []rankItem{a, twin}, 2, []string{"a", "twin"}},
		{"k beyond the list", []rankItem{a, dup, b}, 10, []string{"a", "b", "dup"}},
		{"candidates passed over keep their order", []rankItem{a, dup, {"dup2", 0.98, []float32{0.998, 0.06, 0}}, far}, 2, []string{"a", "far", "dup", "dup2"}},
		{"k of one picks the most relevant", []rankItem{b, a}, 1, []string{"a", "b"}},
		{"zero scores are left alone", []rankItem{{id: "x"}, {id: "y"}}, 2, []string{"x", "y"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			items := slices.Clone(tc.items)
			Diversify(items, tc.k, MMRLambda, func(it rankItem) float32 { return it.score }, func(it rankItem) []float32 { return it.vec })
			got := make([]string, len(items))
			for i, it := range items {
				got[i] = it.id
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRankedSlotKeepsTheBestWithinLimit(t *testing.T) {
	t.Parallel()
	desc := func(a, b int) int { return b - a }
	var s []int
	for _, v := range []int{3, 9, 1, 7, 5} {
		if slot := rankedSlot(s, 3, v, desc); slot >= 0 {
			s = insertRanked(s, 3, slot, v)
		}
	}
	if !slices.Equal(s, []int{9, 7, 5}) {
		t.Errorf("got %v, want [9 7 5]", s)
	}
}
