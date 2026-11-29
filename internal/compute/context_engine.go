package compute

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/textutil"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/memory"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"

	"github.com/jmylchreest/lobslaw/pkg/promptgen"

	"github.com/jmylchreest/lobslaw/internal/promptguard"
)

// ContextEngine assembles per-turn contextual additions to the
// system prompt: semantic memory recall, heuristic tool filtering,
// and eventually a preflight classifier that routes to a cheap
// model before the main turn.
//
// Openclaw's ContextEngine is the design reference; lobslaw's
// version is narrower because we don't have a session-DAG yet.
// What we do have: vector-backed episodic memory, a tool
// registry, and a multi-provider RoleMap — enough to compute
// "relevant memory + likely-useful tools" per turn.
type ContextEngine struct {
	// now is the clock recency weighting reads. A field so a test can
	// age a record without sleeping.
	now func() time.Time

	maxRecallTokens int

	store      *memory.Store
	embedder   EmbeddingProvider
	crossOwner CrossOwnerAuthorizer
	log        *slog.Logger

	maxRecall int

	// Relevance floors, one per strategy. Two rather than one because
	// the scores are not the same measurement: semantic is cosine
	// between a query and a passage embedding, lexical is the fraction
	// of query tokens found as substrings. Both land in 0..1, which is
	// what makes a single knob tempting and wrong — MiniLM puts
	// unrelated English around 0.1-0.3, while one surviving query
	// token matching gives lexical a flat 1.0.
	minSemanticScore float32
	minLexicalScore  float32
}

// ContextEngineConfig wires the engine. A nil store or embedder
// disables the corresponding feature silently — partially
// configured deployments still benefit from whichever primitive
// they have.
type ContextEngineConfig struct {
	Store    *memory.Store
	Embedder EmbeddingProvider
	Logger   *slog.Logger

	// CrossOwner decides whether this turn's caller may recall across
	// owners. Nil never widens — see ReadAudience. Passive recall is
	// the most dangerous place to get this wrong, because it runs with
	// no tool call in front of it and its output lands in the system
	// prompt rather than anywhere the user can see it.
	CrossOwner CrossOwnerAuthorizer

	// MaxRecall caps the number of memory records injected into the
	// prompt per turn. Zero takes DefaultMaxRecall.
	MaxRecall int

	// MaxRecallTokens caps their estimated size. Zero takes
	// DefaultMaxRecallTokens.
	//
	// Both bounds apply and the tighter one wins, because they answer
	// different questions. The count is what an operator reasons about
	// — "how many things should it remember at me" — while the size is
	// what the context window actually charges for: each record is
	// truncated at 800 characters, so three of them is anywhere from a
	// line to most of a page. Conversation history has been
	// token-budgeted since ContextBudget; recall was the one input
	// still bounded only by cardinality.
	MaxRecallTokens int

	// MinSemanticScore is the cosine similarity a memory must reach on
	// the semantic path before it may enter the prompt. Zero takes
	// DefaultMinSemanticScore; negative disables the floor.
	//
	// This is a RELEVANCE gate, and it is the only one there was. The
	// two existing bounds are both about volume — how many records,
	// how many tokens — so a turn whose best match was noise still got
	// the top DefaultMaxRecall of that noise. Vector search returns the
	// nearest neighbours it has, not the near ones; on a small corpus
	// the nearest neighbour to "Hey you there?" is whatever happens to
	// exist.
	MinSemanticScore float32

	// MinLexicalScore is the same gate for the fallback path, measured
	// as the fraction of query tokens present in the record. Zero takes
	// DefaultMinLexicalScore; negative disables the floor.
	MinLexicalScore float32
}

// NewContextEngine is safe to call with an empty config; the
// engine will no-op where primitives are missing.
func NewContextEngine(cfg ContextEngineConfig) *ContextEngine {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	maxRecall := cfg.MaxRecall
	if maxRecall <= 0 {
		maxRecall = DefaultMaxRecall
	}
	maxRecallTokens := cfg.MaxRecallTokens
	if maxRecallTokens <= 0 {
		maxRecallTokens = DefaultMaxRecallTokens
	}
	// Zero means "unset, take the default" for consistency with the
	// bounds above; a NEGATIVE value is the explicit off switch. A
	// floor of 0 cannot be the disable value because 0 is a meaningful
	// cosine — it is the floor an operator would type meaning "let
	// anything non-opposed through", and reading that as "use the
	// default 0.28" would silently ignore them.
	minSemantic := cfg.MinSemanticScore
	if minSemantic == 0 {
		minSemantic = DefaultMinSemanticScore
	}
	minLexical := cfg.MinLexicalScore
	if minLexical == 0 {
		minLexical = DefaultMinLexicalScore
	}
	return &ContextEngine{
		now:              time.Now,
		store:            cfg.Store,
		embedder:         cfg.Embedder,
		crossOwner:       cfg.CrossOwner,
		log:              logger,
		minSemanticScore: minSemantic,
		minLexicalScore:  minLexical,
		maxRecall:        maxRecall,
		maxRecallTokens:  maxRecallTokens,
	}
}

// ContextAssembly is the output of the engine's per-turn run.
//
// Blocks rather than a rendered string, so recall goes through
// promptgen.WrapContext like every other untrusted input. Rendering
// here meant a second implementation of the delimiter contract — a
// bespoke <relevant_context> tag that BuildSafety never trained the
// model on — free to drift from the one the safety block teaches.
//
// RecallIDs carries the episodic record ids so callers can cite or
// track retrieval rate without re-scanning.
type ContextAssembly struct {
	Blocks    []promptgen.ContextBlock
	RecallIDs []string
}

// Rendered returns the recall blocks as one wrapped string, or empty
// when nothing was recalled.
func (a ContextAssembly) Rendered() string {
	if len(a.Blocks) == 0 {
		return ""
	}
	return promptgen.WrapContext(a.Blocks)
}

// Assemble runs per-turn recall against the user message and
// returns the additions to fold into the system prompt. Failures
// degrade silently — a turn with no recall is still useful; a
// turn that crashes on recall is useless.
func (e *ContextEngine) Assemble(ctx context.Context, userMessage string) ContextAssembly {
	userMessage = strings.TrimSpace(userMessage)
	if userMessage == "" || e.store == nil {
		return ContextAssembly{}
	}

	// Scoped to the turn's caller. This path is the reason Audience is a
	// required argument: passive recall runs on every turn with no tool
	// call in front of it, so an unscoped search here puts one user's
	// memories into another user's system prompt before they have said
	// anything. An unidentified turn yields the zero Principal, which
	// still sees shared and legacy records but nothing owned.
	//
	// A caller policy has granted cross-owner read widens to
	// Everyone(); nothing else does, including a caller who merely
	// holds role:operator.
	turn, _ := turn.IdentityFrom(ctx)
	audience := ReadAudience(ctx, turn, e.crossOwner)

	entries, strategy := e.recall(ctx, audience, userMessage)
	if len(entries) == 0 {
		return ContextAssembly{}
	}
	e.log.Debug("context-engine: recall", "strategy", strategy, "hits", len(entries))

	e.annotateDisputes(audience, entries)
	return e.assemble(entries, strategy)
}

// assemble ranks the hits and renders the ones that fit.
//
// Split from Assemble so the ranking and the two bounds can be tested
// against records a test supplies, without a store, an embedder and a
// raft behind them. What it decides — which memories the model sees —
// is the part worth pinning.
func (e *ContextEngine) assemble(entries []recallEntry, strategy string) ContextAssembly {
	// Recency folded into the score before ranking.
	//
	// Ranking was pure similarity, so a three-year-old fact and a
	// three-minute-old one competed on wording alone. The decay kernel
	// already existed in dream.go and drove only consolidation — what
	// to prune — never what to recall.
	now := e.now()
	for i := range entries {
		entries[i].score *= recencyWeight(entries[i].rec.Timestamp, now)
	}

	// Deterministic render order: higher score first, then
	// higher importance, then newer.
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].score != entries[j].score {
			return entries[i].score > entries[j].score
		}
		if entries[i].rec.Importance != entries[j].rec.Importance {
			return entries[i].rec.Importance > entries[j].rec.Importance
		}
		return TSNano(entries[i].rec.Timestamp) > TSNano(entries[j].rec.Timestamp)
	})

	ids := make([]string, 0, len(entries))
	blocks := make([]promptgen.ContextBlock, 0, len(entries))
	spent := 0
	for _, entry := range entries {
		content := truncateContext(entry.rec.Context, recallContextMaxBytes)
		// score and when ride on Source, which WrapContext already
		// renders as an attribute — so the metadata survives without a
		// second tag vocabulary to carry it.
		source := fmt.Sprintf("memory:recall score=%.3f", entry.score)
		if entry.rec.Timestamp != nil {
			source += fmt.Sprintf(" when=%s", entry.rec.Timestamp.AsTime().Format("2006-01-02 15:04"))
		}
		// PROVENANCE, and the reason when= was not enough on its own.
		//
		// A memory whose turn called a tool is a record of what that
		// system said at that moment, not a durable fact — and the
		// prose gives no clue which it is. "Added chocolate to the
		// list" and "prefers terse replies" are both true accounts of
		// the past; only one of them is still true, and only one of
		// them has a tool name attached.
		//
		// Bounded because the attribute is a hint, not an audit trail:
		// a turn that called nine tools would push the block's own
		// metadata past the memory it describes.
		if via := entry.rec.Via; len(via) > 0 {
			if len(via) > maxRenderedVia {
				via = via[:maxRenderedVia]
			}
			source += " via=" + strings.Join(via, ",")
		}
		// A disputed memory travels with the memory it disagrees
		// with, in one block, so the model reads both or neither.
		// Across two blocks the budget could take one and drop the
		// other, which is how a contradiction becomes a confident
		// wrong answer.
		//
		// Rendered BEFORE the budget check below, so the pair is
		// costed as the single thing it is.
		if entry.dispute != nil {
			source += " disputed=" + entry.dispute.verdict
			content += "\n[" + entry.dispute.verdict + "] this disagrees with"
			if !entry.dispute.when.IsZero() {
				content += " (" + entry.dispute.when.Format("2006-01-02") + ")"
			}
			content += ": " + entry.dispute.counterpart
		}

		// Highest-scoring first, so the budget keeps the best of what
		// fits rather than whatever happened to be cheap. A single
		// record over budget is still admitted when nothing has been
		// taken yet: recalling one long memory beats recalling none
		// and leaving the turn to guess.
		// Both bounds here, so neither depends on a strategy having
		// applied it. The strategies limit their own hits for
		// efficiency; this is what guarantees the invariant.
		if len(blocks) >= e.maxRecall {
			break
		}
		cost := estimateTokens(Message{Content: content})
		if len(blocks) > 0 && spent+cost > e.maxRecallTokens {
			break
		}
		spent += cost
		ids = append(ids, entry.rec.Id)
		blocks = append(blocks, promptgen.ContextBlock{
			Source:   source,
			Category: promptgen.CategoryLongTerm,
			Trust:    promptgen.TrustUntrusted,
			Content:  content,
		})
	}

	return ContextAssembly{Blocks: blocks, RecallIDs: ids}
}

// minLexicalTerms is how many scoring terms a message must have before
// passive lexical recall will look at it.
//
// Not a floor, because no floor reaches this. The lexical score is
// matched terms over total terms, so a one-term query is quantised to
// {0, 1}: the greeting "Hey you there?" survives tokenisation as the
// single term "hey" and scores a perfect 1.0 on any record that
// matches it — the identical score a fully-matched query gets. Two
// values that must be treated differently and are literally equal
// cannot be separated by comparing them to anything.
//
// Two is the smallest number that makes the score carry information at
// all. Deliberately not configurable: it is not a preference about how
// much recall you want, it is the point below which the measurement
// stops meaning anything, and an operator setting it to 1 would be
// turning the metric off rather than tuning it.
const minLexicalTerms = 2

// maxRenderedVia bounds how many tool names a recall block names.
const maxRenderedVia = 3

// recallStats is what a vector recall pass observed, as opposed to
// what it returned. Only the caller's control flow and the debug log
// read it; it never reaches the prompt.
type recallStats struct {
	// candidates is how many hits the search produced BEFORE the
	// audience, quarantine and relevance filters.
	candidates int
	// bestRejected is the highest score the floor turned away, or 0
	// when it turned away nothing.
	bestRejected float32
}

// recallEntry is one memory chosen for the prompt, with the score
// that chose it. The score's SCALE depends on the strategy — cosine
// for semantic, matched-token fraction for lexical — which is
// harmless because a turn uses exactly one strategy, and both are
// 0..1 so the rendered attribute stays readable either way.
type recallEntry struct {
	rec   *lobslawv1.EpisodicRecord
	score float32
	// dispute is what Dream concluded about this memory, when it
	// concluded anything. Nil for almost everything.
	dispute *disputeNote
}

// disputeNote is one disagreement, rendered with the memory it is
// about.
//
// It carries the OTHER SIDE, not just a flag. Telling a model that a
// memory is disputed and not what it is disputed with leaves it worse
// off than saying nothing: it now knows one of its facts is unreliable
// and has no way to work out which way. The previous design wrote a
// tag and nothing read it, which had the same effect for a different
// reason.
type disputeNote struct {
	verdict string
	// counterpart is the competing memory's text, already truncated.
	counterpart string
	// when is the counterpart's timestamp, so "which of these is
	// current" is answerable from the prompt rather than guessed.
	when time.Time
}

// annotateDisputes attaches Dream's verdicts to the hits that have
// one.
//
// The counterpart is re-checked against the audience rather than
// trusted because it shares a verdict with something readable: a
// dispute can name a record this caller may not see, and rendering it
// would leak that record's text through the back door of an argument
// about it.
func (e *ContextEngine) annotateDisputes(audience memory.Audience, entries []recallEntry) {
	if e.store == nil {
		return
	}
	for i := range entries {
		verdicts, err := memory.DisputesFor(e.store, entries[i].rec.Id)
		if err != nil || len(verdicts) == 0 {
			continue
		}
		v := verdicts[0]
		for _, other := range memory.CounterpartsOf(v, entries[i].rec.Id) {
			raw, err := e.store.Get(memory.BucketEpisodicRecords, other)
			if err != nil {
				continue
			}
			var epi lobslawv1.EpisodicRecord
			if err := proto.Unmarshal(raw, &epi); err != nil {
				continue
			}
			if !audience.AllowsEpisodic(&epi) || e.quarantined(&epi) {
				continue
			}
			text := epi.Context
			if text == "" {
				text = epi.Event
			}
			note := &disputeNote{
				verdict:     v.GetVerdict(),
				counterpart: truncateContext(text, recallDisputeMaxBytes),
			}
			if epi.Timestamp != nil {
				note.when = epi.Timestamp.AsTime()
			}
			entries[i].dispute = note
			break
		}
	}
}

// recall picks a strategy and returns what it found, plus the name of
// the strategy for the log.
//
// EVERY embedding-shaped failure lands on lexical — embedder absent,
// embed failed, or vector search errored. Returning an empty assembly
// instead fails silently on every turn: a node with no [embeddings]
// block would run permanently with no passive recall and say nothing
// about it, and an embedding outage would do the same temporarily.
// Lexical recall is worse than
// semantic — it cannot match a paraphrase — but it is a great deal
// better than nothing, and memory_search has had exactly this fallback
// all along.
func (e *ContextEngine) recall(ctx context.Context, audience memory.Audience, userMessage string) ([]recallEntry, string) {
	if e.embedder == nil {
		return e.lexicalRecall(audience, userMessage), "lexical (no embedder configured)"
	}
	// EmbedQuery, not Embed: this is the user's question, and an
	// asymmetric model wants the query prefix on it rather than the
	// passage one.
	vec, err := e.embedder.EmbedQuery(ctx, userMessage)
	if err != nil {
		// A cancelled turn wants no recall, so it does not pay for the lexical scan either.
		if ctx.Err() != nil {
			return nil, "cancelled"
		}
		// WARN rather than Debug: an embedding outage silently
		// downgrades every turn's recall, and the operator needs to
		// see it to diagnose (wrong API key, provider blocklist, dim
		// mismatch, etc.).
		e.log.Warn("context-engine: embed failed; falling back to lexical recall", "err", err)
		return e.lexicalRecall(audience, userMessage), "lexical (embed failed)"
	}
	entries, stats, err := e.vectorRecall(ctx, audience, vec)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "cancelled"
		}
		e.log.Warn("context-engine: vector search failed; falling back to lexical recall", "err", err)
		return e.lexicalRecall(audience, userMessage), "lexical (vector search failed)"
	}
	// A search that found neighbours and rejected all of them has
	// ANSWERED the question — nothing stored is relevant to this turn —
	// and must not fall through to the lexical path, which would
	// re-admit the same records under a weaker test and make the floor
	// look like it was working while doing nothing. The fallback below
	// exists for an unsearchable corpus, which is the case where the
	// search produces no candidates at all.
	if len(entries) == 0 && stats.candidates > 0 {
		// best_score against min_score is the whole diagnostic: a
		// rejection at 0.24 under a 0.25 floor is a tuning question, a
		// rejection at 0.05 is the feature working.
		e.log.Debug("context-engine: recall floored",
			"candidates", stats.candidates,
			"best_score", stats.bestRejected,
			"min_score", e.minSemanticScore)
		return nil, "semantic (all below floor)"
	}
	// ZERO HITS IS A SUCCESS, and that is the trap.
	//
	// vectorSearch skips records whose embedding width differs from the
	// query's — deliberately, with a warning — and returns no error. So
	// the two moments a corpus is most likely to be unsearchable both
	// arrive here as a clean empty result: the day embeddings are first
	// enabled and every existing record has no vector at all, and the
	// day the model changes width and every old vector is skipped.
	//
	// Falling back costs one bucket scan on a genuine miss. Not falling
	// back costs every memory the node holds, silently, until somebody
	// notices recall has stopped working.
	if len(entries) == 0 {
		if lex := e.lexicalRecall(audience, userMessage); len(lex) > 0 {
			return lex, "lexical (no vector hits)"
		}
		return nil, "semantic (no hits)"
	}
	return entries, "semantic"
}

// vectorRecall is the semantic path: search the vector store, then
// dereference each hit to the episodic records it summarises.
// The stats return exists so the caller can tell "the corpus yielded
// nothing" from "the corpus yielded things and none were relevant
// enough" — see recall, where only the first of those may fall back —
// and so an operator tuning the floor can see what it is rejecting.
func (e *ContextEngine) vectorRecall(ctx context.Context, audience memory.Audience, vec []float32) ([]recallEntry, recallStats, error) {
	hits, err := memory.VectorSearch(ctx, e.store, vec, e.maxRecall*recallOverfetchFactor,
		audience, "", lobslawv1.Retention_RETENTION_UNSPECIFIED)
	if err != nil {
		return nil, recallStats{}, err
	}
	stats := recallStats{candidates: len(hits)}

	seen := map[string]bool{}
	entries := make([]recallEntry, 0, e.maxRecall)
	for _, h := range hits {
		for _, sid := range h.Record().SourceIds {
			if seen[sid] {
				continue
			}
			seen[sid] = true
			raw, err := e.store.Get(memory.BucketEpisodicRecords, sid)
			if err != nil {
				continue
			}
			var epi lobslawv1.EpisodicRecord
			if err := proto.Unmarshal(raw, &epi); err != nil {
				continue
			}
			// Re-checked rather than inherited from the vector that
			// pointed here: a legacy or shared vector can carry
			// SourceIds into a private episodic record, and this is
			// the path that puts recalled text into the system prompt.
			if !audience.AllowsEpisodic(&epi) {
				continue
			}
			if e.quarantined(&epi) {
				continue
			}
			// Floored on the RAW similarity, before recency weighting
			// multiplies it down. Relevance decides whether a memory
			// may be recalled at all; recency only orders what already
			// qualifies. Applied after the decay instead, a fact that
			// is perfectly on topic and two years old would drop under
			// the floor for being old — which is exactly what
			// recallRecencyFloor exists to prevent, undone one step
			// later in the pipeline.
			if h.Score() < e.minSemanticScore {
				// Tracked, not just dropped. Without the best rejected
				// score there is no way to tell a floor that is barely
				// too tight from one that is nowhere near — both log
				// as "rejected N candidates", and the operator has to
				// guess which way to move it.
				if h.Score() > stats.bestRejected {
					stats.bestRejected = h.Score()
				}
				continue
			}
			entries = append(entries, recallEntry{rec: &epi, score: h.Score()})
			if len(entries) >= e.maxRecall {
				break
			}
		}
		if len(entries) >= e.maxRecall {
			break
		}
	}
	return entries, stats, nil
}

// lexicalRecall is the fallback path: token overlap against the
// episodic records directly, with no vector store in the way.
//
// It reaches episodic records WITHOUT the SourceIds dereference the
// vector path needs, because it matches their text in the first
// place. That also means it can find records written before any
// embedder existed, which the semantic path cannot.
func (e *ContextEngine) lexicalRecall(audience memory.Audience, userMessage string) []recallEntry {
	// Counted BEFORE the scan, so a query too short to grade costs no
	// bucket walk at all.
	tokens := len(TokeniseQuery(userMessage))
	if tokens < minLexicalTerms {
		// Includes the zero case. Declining is the whole point: the
		// score is matched-terms over total-terms, so a single-term
		// query can only ever score 0 or 1 — and a 1 here means one
		// word appeared somewhere, which is indistinguishable from a
		// full-query match and clears any floor an operator could set.
		//
		// This is the passive path only. memory_search runs the same
		// scan through RunSubstringSearch and is deliberately NOT
		// subject to this: searching for one word is a perfectly good
		// thing to ask for explicitly. What is not good is a bare
		// "morning" silently retrieving whatever record happens to
		// contain that word and presenting it as relevant context.
		return nil
	}
	// Over-fetch for the same reason the vector path does: the
	// quarantine filter below can empty out an otherwise full page.
	hits, err := lexicalEpisodicSearch(e.store, audience, userMessage, "", e.maxRecall*recallOverfetchFactor)
	if err != nil {
		e.log.Warn("context-engine: lexical recall failed", "err", err)
		return nil
	}
	entries := make([]recallEntry, 0, e.maxRecall)
	for _, h := range hits {
		if e.quarantined(h.rec) {
			continue
		}
		// Normalised to 0..1 so the rendered score= attribute means
		// the same kind of thing it does on the semantic path.
		score := float32(h.score) / float32(tokens)
		if score < e.minLexicalScore {
			continue
		}
		entries = append(entries, recallEntry{
			rec:   h.rec,
			score: score,
		})
		if len(entries) >= e.maxRecall {
			break
		}
	}
	return entries
}

// quarantined reports whether a record was flagged at ingest.
//
// The record is KEPT — it is usually the evidence — but recall is the
// path that replays it into a prompt on every later turn, which is the
// whole reason it was flagged. Both recall strategies check it; the
// memory_search tool deliberately does not, because there the model
// asked for it by name.
func (e *ContextEngine) quarantined(rec *lobslawv1.EpisodicRecord) bool {
	if !promptguard.IsQuarantined(rec.Tags) {
		return false
	}
	e.log.Warn("context engine: skipping quarantined record in recall",
		"id", rec.Id, "tags", rec.Tags)
	return true
}

// DefaultMaxRecallTokens bounds the estimated size of recall.
//
// Roughly three full-length records: enough that the count is usually
// what binds, so the size bound only fires when records are unusually
// long — which is the case it exists for. A budget that fires on
// ordinary turns would be a second cap on the same thing rather than a
// guard against the pathological one.
const DefaultMaxRecallTokens = 700

// DefaultMaxRecall is how many memories reach the prompt when the
// operator has not said. Enough for continuity, few enough that a turn
// is not drowned in context the user did not ask about.
//
// Worth raising only once ranking is sound: before recency weighting
// existed, a larger budget bought more chances for the same stale
// record to keep winning rather than better recall.
const DefaultMaxRecall = 3

// DefaultMinSemanticScore and DefaultMinLexicalScore are the relevance
// floors recall applies when the operator has not said.
//
// MEASURED, not chosen. TestCalibrateRecallFloor in
// context_engine_calibration_test.go embeds a labelled corpus with the
// real all-MiniLM-L6-v2 checkpoint and reports the score distributions
// of related and unrelated pairs; the numbers below come from that run
// and the test prints what it would recommend if the corpus changes.
// Rerun it with LOBSLAW_EMBEDDER_MODEL set before editing either.
//
// The semantic figure is the LOWEST that silences every contentless
// query in the corpus, not the one that maximises accuracy. The two
// errors do not cost the same: a memory wrongly admitted is read in
// context and usually harmless, while one wrongly withheld is
// invisible — the turn behaves as though it were never stored and
// nothing logs a miss. So where the sweep offers a range, take the
// bottom of it.
//
// At 0.25 the measured corpus keeps 36 of 37 question-answering
// pairs, cuts 98.1% of unrelated ones, and leaves all 27 greetings
// with nothing to recall. Be aware the bands touch: the worst
// greeting reaches 0.249 and the weakest real match 0.214, so this is
// a narrow choice inside a contested region rather than a gap in the
// data. It removes the bulk of the problem; it is not a clean
// separation, and no single number would be.
const DefaultMinSemanticScore = 0.25

// DefaultMinLexicalScore is the same floor for the fallback path,
// measured by TestCalibrateLexicalRecallFloor. At 0.30 that corpus
// keeps 97.3% of question-answering pairs and cuts 97.8% of unrelated
// ones.
//
// The floor alone never silenced a contentless query, and could not:
// two properties of the scorer put that out of a threshold's reach.
// Both are now fixed at the source rather than compensated for here —
// matchesAtWordStart stopped "hey" matching inside "they", and
// minLexicalTerms declines a query too short to grade. Between them
// the worst greeting in the measured corpus fell from a perfect 1.0
// to 0.5, and the number that can match anything at all halved.
//
// What remains at 0.5 is a two-term message where one ordinary word
// lands — "quick question", "got a sec?". Those need a wider stopword
// vocabulary, not a different number here, and the words involved are
// content in other questions, so the list is a judgement call rather
// than an oversight. TestCalibrateLexicalRecallFloor names every
// residual so the decision is made against evidence.
const DefaultMinLexicalScore = 0.30

// Recency weighting for recall ranking.
//
// Deliberately gentler than consolidation's kernel, because the two
// answer different questions. Dream asks "should this be pruned",
// where a 14-day half-life is right. Recall asks "which of these is
// more likely what they mean now", and a fact from last month is not
// half as relevant as one from this week.
const (
	// recallHalfLife is when recency has cost a record half of what
	// it can cost. Ninety days: long enough that a fact stated once
	// last season still competes, short enough that this week's
	// version of a changed fact wins.
	recallHalfLife = 90 * 24 * time.Hour

	// recallRecencyFloor is the share of its similarity score the
	// oldest record keeps.
	//
	// Without a floor this is not weighting, it is deletion: at any
	// half-life, exp decay takes a year-old record to a rounding
	// error and "the user lives in Leeds", said once and still true,
	// stops being recallable. Recency should break ties and tilt the
	// ordering. It should never overrule relevance outright, because
	// the model asking about someone's home city wants the answer
	// whenever it was learned.
	recallRecencyFloor = 0.5
)

// recencyWeight returns a multiplier in [recallRecencyFloor, 1].
//
// An undated record scores 1 rather than the floor. Age unknown is not
// age proven — penalising it would quietly demote every record written
// before timestamps, and a missing field is a gap in what we know
// rather than evidence about the record.
func recencyWeight(ts *timestamppb.Timestamp, now time.Time) float32 {
	if ts == nil {
		return 1
	}
	age := now.Sub(ts.AsTime())
	if age < 0 {
		// A clock skew between nodes must not make a record score
		// above a fresh one.
		age = 0
	}
	decay := math.Exp(-math.Ln2 * age.Seconds() / recallHalfLife.Seconds())
	return float32(recallRecencyFloor + (1-recallRecencyFloor)*decay)
}

func truncateContext(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return textutil.Truncate(s, "…", max)
}

// lexicalEpisodicSearch is the ranking half of the substring search,
// split out because the CONTEXT ENGINE needs it too.
//
// Kept reachable by both callers, not just the memory_search tool.
// Passive recall — the path that puts memories in front of the model
// without it having to ask — has no vector form on a node with no
// embedder, so without a lexical form here that node runs every turn
// with no recall at all and only ever sees a memory the model went
// looking for.
//
// Deliberately does NOT filter quarantined records. RunSubstringSearch
// never did, and the two callers want different things: a model that
// explicitly asks for a record may see a flagged one, but passive
// recall replays it into every later prompt unasked. The context
// engine applies that filter itself, exactly as its vector path does.
func lexicalEpisodicSearch(store *memory.Store, audience memory.Audience, query, tagFilter string, limit int) ([]lexicalHit, error) {
	tokens := TokeniseQuery(query)
	if len(tokens) == 0 {
		return nil, nil
	}
	var hits []lexicalHit
	err := store.ForEach(memory.BucketEpisodicRecords, func(_ string, raw []byte) error {
		var r lobslawv1.EpisodicRecord
		if err := proto.Unmarshal(raw, &r); err != nil {
			return nil
		}
		if !audience.AllowsEpisodic(&r) {
			return nil
		}
		if tagFilter != "" && !slices.Contains(r.Tags, tagFilter) {
			return nil
		}
		hay := strings.ToLower(r.Event + " " + r.Context)
		matches := 0
		for _, tok := range tokens {
			if matchesAtWordStart(hay, tok) {
				matches++
			}
		}
		if matches == 0 {
			return nil
		}
		hits = append(hits, lexicalHit{rec: &r, score: matches})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan: %w", err)
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		if hits[i].rec.Importance != hits[j].rec.Importance {
			return hits[i].rec.Importance > hits[j].rec.Importance
		}
		return TSNano(hits[i].rec.Timestamp) > TSNano(hits[j].rec.Timestamp)
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, nil
}

// matchesAtWordStart reports whether tok appears in hay at the start of
// a word.
//
// This was strings.Contains, which matches anywhere — including inside
// a longer word. That is not a near-miss, it is a different word:
// "hey" matched "they", so the greeting "Hey you there?" scored a
// PERFECT 1.0 against any record containing "they", of which there are
// many in ordinary prose. Every short message had a hidden supply of
// spurious full-marks matches.
//
// Anchored at the start rather than at both ends, so the accidental
// prefix behaviour survives deliberately: "run" should still find
// "running", and this package has no stemmer to recover that if the
// match were made exact. What it no longer does is match a suffix or
// an interior, which is where every false positive came from.
//
// Space-free scripts (Han, kana, Hangul, Thai) have no word boundary to
// anchor on, so a match touching one is accepted anywhere (#477).
func matchesAtWordStart(hay, tok string) bool {
	first, _ := utf8.DecodeRuneInString(tok)
	for i := 0; i+len(tok) <= len(hay); {
		j := strings.Index(hay[i:], tok)
		if j < 0 {
			return false
		}
		at := i + j
		if at == 0 {
			return true
		}
		// The rune BEFORE the match decides it. Decoded rather than
		// indexed by byte: a multi-byte letter before the match is
		// still a letter, and treating its trailing byte as a
		// non-letter would let "hey" match "théy".
		prev, size := utf8.DecodeLastRuneInString(hay[:at])
		if isSpaceFreeScript(first) || isSpaceFreeScript(prev) {
			return true
		}
		if size == 0 || !(unicode.IsLetter(prev) || unicode.IsDigit(prev)) {
			return true
		}
		i = at + 1
	}
	return false
}

// isSpaceFreeScript identifies scripts whose letters need no intervening word spaces.
func isSpaceFreeScript(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Thai)
}

// lexicalQueryFields splits space-free script runs into overlapping character bigrams, retaining singletons.
func lexicalQueryFields(query string) []string {
	fields := strings.Fields(strings.ToLower(query))
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		for len(field) > 0 {
			first, _ := utf8.DecodeRuneInString(field)
			spaceFree := isSpaceFreeScript(first)
			end := len(field)
			for i, r := range field {
				if isSpaceFreeScript(r) != spaceFree {
					end = i
					break
				}
			}
			run := field[:end]
			field = field[end:]
			if !spaceFree {
				out = append(out, run)
				continue
			}
			runes := []rune(run)
			if len(runes) < lexicalBigramRunes {
				out = append(out, run)
				continue
			}
			for i := 0; i+lexicalBigramRunes <= len(runes); i++ {
				out = append(out, string(runes[i:i+lexicalBigramRunes]))
			}
		}
	}
	return out
}

// TokeniseQuery lowercases words and script bigrams, preserving order while dropping short words and stopwords.
func TokeniseQuery(query string) []string {
	fields := lexicalQueryFields(query)
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		// Strip trailing punctuation the user types casually.
		f = strings.Trim(f, ".,!?;:'\"()[]、。，！？；：「」『』（）【】")
		if len(f) < minLexicalWordBytes {
			continue
		}
		// Contractions reduced to their head word BEFORE the stopword
		// check, or the list silently fails on the forms people
		// actually type. "what" is a stopword and "what's" was not, so
		// "what's new?" kept a term the identical question "what is
		// new?" drops — and the stopword list looked complete while
		// leaking every apostrophe form in it.
		//
		// The head word is also the right token to SEARCH for when it
		// survives: a possessive like "john's" should match "john".
		if head, ok := strings.CutSuffix(f, "'s"); ok && len(head) >= minLexicalWordBytes {
			f = head
		} else if head, ok := strings.CutSuffix(f, "n't"); ok && len(head) >= minLexicalWordBytes {
			f = head
		}
		if memorySearchStopwords[f] {
			continue
		}
		out = append(out, f)
	}
	return out
}

func TSNano(ts *timestamppb.Timestamp) int64 {
	if ts == nil {
		return 0
	}
	return ts.AsTime().UnixNano()
}

// lexicalHit is a record and how many query tokens it matched.
type lexicalHit struct {
	rec   *lobslawv1.EpisodicRecord
	score int
}

// RunSubstringSearch does tokenised BM25-ish lexical matching —
// NOT a single-substring match. Splits the query into words,
// drops noise (2-char and shorter), matches each word against the
// record's Event+Context lowercase. Score = number of distinct
// matching words weighted by importance. Rescues the common case
// where the user's phrasing doesn't literally contain the stored
// phrase — "where do I live" finds "User lives in Yorkshire" on
// the word "live" alone.
func RunSubstringSearch(store *memory.Store, audience memory.Audience, query, tagFilter string, limit int) ([]byte, int, error) {
	hits, err := lexicalEpisodicSearch(store, audience, query, tagFilter, limit)
	if err != nil {
		return nil, 1, fmt.Errorf("memory_search: %w", err)
	}
	results := make([]map[string]any, 0, len(hits))
	for _, h := range hits {
		results = append(results, EpisodicToMap(h.rec, 0))
	}
	payload, err := json.Marshal(map[string]any{
		"query":    query,
		"results":  results,
		"strategy": "tokenised-substring",
	})
	if err != nil {
		return nil, 1, err
	}
	return payload, 0, nil
}

// memorySearchStopwords are low-signal words that generate too
// many hits to be useful. Conservative list — only the absolute
// worst offenders.
var memorySearchStopwords = map[string]bool{
	"the": true, "and": true, "for": true, "but": true, "are": true,
	"was": true, "were": true, "has": true, "have": true, "had": true,
	"can": true, "you": true, "your": true, "this": true, "that": true,
	"what": true, "how": true, "why": true, "when": true, "where": true,
	"who": true, "which": true, "with": true, "from": true, "there": true,
	"then": true, "them": true, "they": true, "their": true, "will": true,
	"would": true, "could": true, "should": true, "about": true, "some": true,
	"all": true, "any": true, "not": true, "yes": true, "just": true,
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
