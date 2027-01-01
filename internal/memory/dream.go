package memory

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/ids"
	"github.com/jmylchreest/lobslaw/internal/turn"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/textutil"
)

// Summarizer turns a set of source events into a consolidated
// summary text plus an embedding for vector indexing. The node wires
// a provider-backed one once the resolver exists; until then, and on
// nodes that have no summarisation provider, it is nil — which makes
// Dream skip the consolidation step while still running score +
// prune.
// placeholderCommitmentLabel stands in for a commitment with no label
// when consolidation renders one. Consolidation output is read by a
// person, and a blank line item cannot be recognised or acted on.
const placeholderCommitmentLabel = "(unlabelled commitment)"

type Summarizer interface {
	Summarize(ctx context.Context, events []string) (summary string, embedding []float32, err error)
}

// DreamConfig tunes Dream/REM behaviour.
type DreamConfig struct {
	// MaxCandidates bounds how many top-scoring records are
	// passed to the Summarizer in one run. Default 10.
	MaxCandidates int

	// PruneThreshold is the minimum score for an episodic record
	// (non-long-term retention only) to survive the prune step.
	// Default 0.1. long-term records are never auto-pruned.
	PruneThreshold float32

	// HalfLife is the recency-decay half-life. Default 14 days —
	// records a half-life old score half as much as fresh ones.
	HalfLife time.Duration

	// CommitmentGrace is the minimum age a fired (status=done)
	// commitment must reach before the dream pass digests it into
	// episodic memory and deletes the original. Default 24h — gives
	// the user a window to ask "what did you remind me about today"
	// against the live commitment listing before history-mode is
	// required.
	CommitmentGrace time.Duration

	// MaxMergeClusters bounds how many near-duplicate clusters one
	// pass adjudicates. Default 10. Each is an LLM call, so this is
	// the knob between "memory tidies itself" and "memory bills you
	// nightly".
	MaxMergeClusters int

	// Now is the wall-clock function for tests to override.
	Now func() time.Time
}

// DreamRunner encapsulates the state needed to run a Dream pass.
// Writes go through raft.Apply; reads hit the local store directly.
type DreamRunner struct {
	store      *Store
	raft       *RaftNode
	summarizer Summarizer // nil until the node calls SetSummarizer
	// adjudicator decides what near-duplicate clusters mean. Nil
	// makes the merge phase ABSENT rather than inert — see
	// adjudicator.go for why that distinction is the whole point.
	adjudicator Adjudicator
	// embedder indexes what a merge writes. Nil means a merged record
	// is stored but not findable by meaning, which is why Remember
	// takes it rather than assuming one.
	embedder        Embedder
	embedDraining   atomic.Bool
	embedFailures   uint32
	embedRetryAfter time.Time
	// pinned is the always-on memory store. Nil disables the pinned
	// consolidation pass entirely, which is what a node without one
	// should do — not guess at a block it cannot read.
	pinned *PinnedStore
	cfg    DreamConfig
	logger *slog.Logger
}

// SetSummarizer swaps in the consolidation-layer summarizer, once the
// provider resolver exists to build one. Safe to call while the runner
// is idle.
func (d *DreamRunner) SetSummarizer(s Summarizer) { d.summarizer = s }

// SetAdjudicator wires the merge phase on. Without it the phase does
// not run: clustering is O(n²) over the vector bucket, and paying
// that nightly to produce verdicts nobody acts on is what the
// previous implementation did.
//
// The embedder comes with it because a merge writes a memory, and a
// memory written without one is findable only by lexical fallback.
func (d *DreamRunner) SetAdjudicator(a Adjudicator, e Embedder) {
	d.adjudicator = a
	d.embedder = e
}

// NewDreamRunner constructs a runner. summarizer may be nil: the node
// boots before the provider resolver exists, and SetSummarizer fills
// it in. A runner without one prunes and selects candidates but
// rewrites nothing.
func NewDreamRunner(raft *RaftNode, store *Store, summarizer Summarizer, cfg DreamConfig, logger *slog.Logger) *DreamRunner {
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.MaxCandidates <= 0 {
		cfg.MaxCandidates = DefaultDreamMaxCandidates
	}
	if cfg.MaxMergeClusters <= 0 {
		cfg.MaxMergeClusters = DefaultDreamMaxMergeClusters
	}
	if cfg.PruneThreshold <= 0 {
		cfg.PruneThreshold = DefaultDreamPruneThreshold
	}
	if cfg.HalfLife <= 0 {
		cfg.HalfLife = DefaultDreamHalfLife
	}
	if cfg.CommitmentGrace <= 0 {
		cfg.CommitmentGrace = DefaultDreamCommitmentGrace
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &DreamRunner{
		store:      store,
		raft:       raft,
		summarizer: summarizer,
		cfg:        cfg,
		logger:     logger,
	}
}

// DreamResult is the outcome of one Dream run.
type DreamResult struct {
	Consolidated int
	Pruned       int
	Candidates   []string // IDs selected for consolidation (may be empty if no Summarizer)
	// Merge is the outcome of near-duplicate adjudication. Zero on a
	// node with no Adjudicator, which never examines a cluster.
	Merge MergeOutcome
	// Pinned is the outcome of the pinned-memory consolidation pass.
	// Zero values are expected on a node with no Summarizer, which
	// never rewrites anything.
	Pinned PinnedConsolidation
	// CommitmentsDigested is the number of fired commitments swept
	// from BucketCommitments during this pass.
	CommitmentsDigested int
	// CommitmentDigests is the number of per-day rollup EpisodicRecords
	// written into episodic memory by this pass.
	CommitmentDigests int
}

// Run performs one Dream/REM pass: score → select → consolidate (if
// Summarizer wired) → prune → write a dream-session episodic record.
//
// Non-leaders return (nil, nil) as a soft skip — the call is cheap
// and dream is supposed to be idempotent/best-effort.
func (d *DreamRunner) Run(ctx context.Context) (*DreamResult, error) {
	if d.raft != nil && !d.raft.IsLeader() {
		d.logger.Debug("dream: not leader, skipping")
		return nil, nil
	}

	now := d.cfg.Now()
	// An embedding failure is logged, not returned, so pruning and consolidation still run.
	if d.raft != nil {
		if err := d.backfillEmbeddings(ctx); err != nil {
			d.logger.Warn("dream: embedding backfill failed", "err", err)
		} else if err := d.drainEmbeddings(ctx, now); err != nil {
			d.logger.Warn("dream: embedding drain failed", "err", err)
		}
	}

	scored, err := d.scoreAll(now)
	if err != nil {
		return nil, fmt.Errorf("score: %w", err)
	}

	// Grouped by OWNER FIRST, then each owner's own top-N.
	//
	// Two reasons, and they are different reasons.
	//
	// The grouping is PRIVACY. A single pass produced one record with
	// no owner, and ownedVisibility reads an empty owner as
	// UNSPECIFIED — readable by all. Every source was PRIVATE, so
	// consolidating them laundered private memories into a public
	// summary of what they said. Stamping one owner on a mixed
	// summary does not fix that; the text still holds the others'
	// content.
	//
	// Selecting per owner is FAIRNESS. Taking the top N across
	// everybody let one busy person's records fill the whole budget,
	// and a quieter person's night would consolidate nothing — no
	// leak, but a silent decision that whoever talked most is the
	// only one whose memories get organised.
	//
	// MaxCandidates therefore bounds ONE PERSON's consolidation, not
	// the pass. On a single-user node the two readings are identical,
	// which is why the old one survived this long.
	var candidates []scoredRecord
	groups := make([][]scoredRecord, 0, 4)
	for _, owned := range groupByOwner(scored) {
		top := d.selectTopN(owned, d.cfg.MaxCandidates)
		if len(top) == 0 {
			continue
		}
		groups = append(groups, top)
		candidates = append(candidates, top...)
	}

	consolidated := 0
	if d.summarizer != nil {
		for _, group := range groups {
			if err := d.consolidate(ctx, group, now); err != nil {
				return nil, fmt.Errorf("consolidate: %w", err)
			}
			consolidated++
		}
	}

	pruned, err := d.prune(scored)
	if err != nil {
		return nil, fmt.Errorf("prune: %w", err)
	}

	// Near-duplicate adjudication over long-term records. After
	// prune, so the decisions are made about records that survived
	// the night rather than ones about to go. Non-fatal: an
	// adjudicator outage leaves the clusters for tomorrow, and they
	// are still there tomorrow.
	mergeOutcome, err := d.mergePhase(ctx, now)
	if err != nil {
		d.logger.Warn("dream: adjudication pass failed", "err", err)
	}

	// Pinned consolidation: tidy blocks that are near their cap, so
	// the pressure produces curation in the background rather than a
	// write failure the user sees. Non-fatal: a summariser outage
	// leaves the block as it is and the threshold fires again
	// tomorrow.
	pinnedResult, err := d.consolidatePinned(ctx, d.pinned)
	if err != nil {
		d.logger.Warn("dream: pinned consolidation failed", "err", err)
	}

	// Commitment digest: roll up fired commitments older than the
	// grace window into per-day episodic summaries, then delete the
	// originals. Keeps BucketCommitments lean for fast listing while
	// preserving the historical fact in vector-searchable form.
	// Failures are non-fatal — log and keep the rest of the pass.
	digested, digests, err := d.digestCommitments(now)
	if err != nil {
		d.logger.Warn("dream: commitment digest failed", "err", err)
	}

	// Logged HERE, not in the scheduler handler, so an on-demand nap
	// and the nightly pass say the same thing. The handler was the
	// only place that reported, which left the tool path — the one
	// somebody uses when they want to watch dream work — silent.
	d.logger.Info("dream: pass completed",
		"consolidated", consolidated,
		"pruned", pruned,
		"clusters", mergeOutcome.Clusters,
		"merged", mergeOutcome.Merged,
		"superseded", mergeOutcome.Superseded,
		"conflicts", mergeOutcome.Conflicts,
		"kept_distinct", mergeOutcome.Distinct,
		"already_decided", mergeOutcome.Skipped,
		"candidates", len(candidates),
	)

	if err := d.logDreamSession(now, len(candidates), consolidated, pruned, digested, digests); err != nil {
		// Don't fail the run for a log-entry error; just warn.
		d.logger.Warn("dream: failed to log session", "err", err)
	}

	ids := make([]string, 0, len(candidates))
	for _, c := range candidates {
		ids = append(ids, c.id)
	}
	result := &DreamResult{
		Consolidated:        consolidated,
		Pruned:              pruned,
		Candidates:          ids,
		Merge:               mergeOutcome,
		Pinned:              pinnedResult,
		CommitmentsDigested: digested,
		CommitmentDigests:   digests,
	}
	d.logger.Info("dream complete",
		"candidates", len(ids),
		"consolidated", consolidated,
		"pruned", pruned,
		"commitments_digested", digested,
		"commitment_digests", digests,
		"pinned_considered", pinnedResult.Considered,
		"pinned_consolidated", pinnedResult.Consolidated,
		"pinned_refused", pinnedResult.Refused,
	)
	return result, nil
}

// scoredRecord is an internal carrier that remembers enough about
// each episodic record to sort, prune, or pass into consolidation
// without re-reading it from the store.
type scoredRecord struct {
	id        string
	record    *lobslawv1.EpisodicRecord
	score     float32
	retention lobslawv1.Retention
}

func (d *DreamRunner) scoreAll(now time.Time) ([]scoredRecord, error) {
	halfLifeSecs := float64(d.cfg.HalfLife.Seconds())
	var out []scoredRecord
	err := d.store.ForEach(BucketEpisodicRecords, func(id string, value []byte) error {
		var rec lobslawv1.EpisodicRecord
		if err := proto.Unmarshal(value, &rec); err != nil {
			return fmt.Errorf("unmarshal episodic %q: %w", id, err)
		}
		if rec.ConnectorProvenance == turn.ProvenanceDerived {
			return nil
		}
		if slices.ContainsFunc(rec.Via, turn.ConnectorTool) {
			return nil
		}
		// Skip consolidated records — they're already summaries.
		if len(rec.SourceIds) > 0 {
			return nil
		}

		ageSecs := 0.0
		if rec.Timestamp != nil {
			ageSecs = now.Sub(rec.Timestamp.AsTime()).Seconds()
			if ageSecs < 0 {
				ageSecs = 0
			}
		}
		recency := float32(math.Exp(-math.Ln2 * ageSecs / halfLifeSecs))

		// Importance defaults to 5 (see service.go), so scores never
		// collapse to zero purely from zero-importance. Access
		// frequency is a future extension — for now everyone starts
		// equal at 1.
		score := float32(rec.Importance) * recency

		out = append(out, scoredRecord{
			id:        id,
			record:    &rec,
			score:     score,
			retention: rec.Retention,
		})
		return nil
	})
	return out, err
}

// selectTopN picks the highest-scored records. Stable sort + slice;
// consolidation sees the same ordering regardless of bbolt iteration
// order.
func (d *DreamRunner) selectTopN(scored []scoredRecord, n int) []scoredRecord {
	if n <= 0 || len(scored) == 0 {
		return nil
	}
	sorted := make([]scoredRecord, len(scored))
	copy(sorted, scored)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].score > sorted[j].score })
	if len(sorted) > n {
		sorted = sorted[:n]
	}
	return sorted
}

// consolidate calls the Summarizer and writes the result as a new
// VectorRecord referencing the source IDs. The summarizer is allowed
// to return an empty summary — in that case we skip the write.
func (d *DreamRunner) consolidate(ctx context.Context, candidates []scoredRecord, now time.Time) error {
	events := make([]string, 0, len(candidates))
	sourceIDs := make([]string, 0, len(candidates))
	retentions := make([]lobslawv1.Retention, 0, len(candidates))
	exposed := false
	for _, c := range candidates {
		exposed = exposed || c.record.UntrustedExposure
		events = append(events, c.record.Event)
		sourceIDs = append(sourceIDs, c.id)
		retentions = append(retentions, c.retention)
	}

	summary, embedding, err := d.summarizer.Summarize(ctx, events)
	if err != nil {
		return err
	}
	if summary == "" {
		return nil
	}

	// Consolidation inherits the highest retention tier among its
	// sources. If all sources were episodic, the consolidation is
	// episodic too — meaning a future dream run can prune it if its
	// own score falls below threshold. Only sources tagged long-term
	// make the consolidation long-term (durable summary).
	// Owner and visibility are INHERITED. A summary of private
	// records is as private as they are; leaving it unowned made it
	// readable by everyone, which is the one outcome consolidation
	// must not produce.
	// Mint once before Raft submission: owners and repeated attempts must not
	// share a key just because they share the pass timestamp.
	owner := candidates[0].record.GetOwner()
	consolidated := &lobslawv1.VectorRecord{
		UntrustedExposure:   exposed,
		ConnectorProvenance: turn.ProvenanceClean,
		Id:                  "dream-" + ids.New(),
		Embedding:           embedding,
		Text:                summary,
		Retention:           consolidationRetention(retentions),
		SourceIds:           sourceIDs,
		CreatedAt:           timestamppb.New(now),
		Owner:               owner,
		Visibility:          strictestVisibility(candidates),
	}
	return d.applyEntry(&lobslawv1.LogEntry{
		Op:      lobslawv1.LogOp_LOG_OP_PUT,
		Id:      consolidated.Id,
		Payload: &lobslawv1.LogEntry_VectorRecord{VectorRecord: consolidated},
	})
}

// consolidationRetention keeps a summary that draws on chat transcripts
// a transcript itself, so transcript filters still leave its chat text out
// of saved-memory recall; the saved facts it drew on keep their own records.
func consolidationRetention(rs []lobslawv1.Retention) lobslawv1.Retention {
	if slices.Contains(rs, lobslawv1.Retention_RETENTION_SESSION) {
		return lobslawv1.Retention_RETENTION_SESSION
	}
	return highestRetention(rs)
}

// highestRetention returns the most durable retention among sources.
// long-term > episodic > session > unspecified.
func highestRetention(rs []lobslawv1.Retention) lobslawv1.Retention {
	best := lobslawv1.Retention_RETENTION_UNSPECIFIED
	for _, r := range rs {
		// Enum values are ordered: UNSPECIFIED=0, SESSION=1,
		// EPISODIC=2, LONG_TERM=3 — higher = more durable.
		if r > best {
			best = r
		}
	}
	return best
}

// prune deletes records whose score is below the threshold, unless
// they carry long-term retention. Returns the count actually removed.
func (d *DreamRunner) prune(scored []scoredRecord) (int, error) {
	count := 0
	for _, r := range scored {
		if r.retention == lobslawv1.Retention_RETENTION_LONG_TERM {
			continue
		}
		if r.score >= d.cfg.PruneThreshold {
			continue
		}
		if err := d.applyEntry(&lobslawv1.LogEntry{
			Op:      lobslawv1.LogOp_LOG_OP_DELETE,
			Id:      r.id,
			Payload: &lobslawv1.LogEntry_EpisodicRecord{EpisodicRecord: &lobslawv1.EpisodicRecord{Id: r.id}},
		}); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

// logDreamSession writes a tiny episodic record summarising what the
// dream pass did. Useful for post-hoc introspection ("what did the
// agent remember to forget last night?").
// logDreamSession records what a run did.
//
// Deliberately UNOWNED, which is the one place that is not a bug.
// visibility.go says an unowned record means a mistake upstream, and
// for a memory it does — but this is an audit line about the system
// rather than something anyone said, and an owner would make it
// recallable. "dream run: 5 candidates, 2 pruned" surfacing in a
// conversation is noise the user cannot act on.
//
// It does not go through Remember for the same reason: Remember exists
// to make user memories readable and findable, and this should be
// neither.
// dreamSessionPrefix is the id prefix every session record carries,
// so "when did dream last run" is a prefix scan rather than a walk of
// episodic memory.
const dreamSessionPrefix = "dream-session-"

func (d *DreamRunner) logDreamSession(now time.Time, candidates, consolidated, pruned, digested, digests int) error {
	session := &lobslawv1.EpisodicRecord{
		ConnectorProvenance: turn.ProvenanceClean,
		Id:                  fmt.Sprintf("%s%d", dreamSessionPrefix, now.UnixNano()),
		Event:               fmt.Sprintf("dream run: %d candidates, %d consolidated, %d pruned, %d commitments digested into %d rollups", candidates, consolidated, pruned, digested, digests),
		Importance:          dreamSessionImportance, // modest; dream sessions aren't the memories themselves
		Timestamp:           timestamppb.New(now),
		Tags:                []string{"dream-session"},
		Retention:           lobslawv1.Retention_RETENTION_LONG_TERM, // survive consolidation so audit trail persists
	}
	return d.applyEntry(&lobslawv1.LogEntry{
		Op:      lobslawv1.LogOp_LOG_OP_PUT,
		Id:      session.Id,
		Payload: &lobslawv1.LogEntry_EpisodicRecord{EpisodicRecord: session},
	})
}

// digestCommitments rolls up fired commitments past the grace window
// into one EpisodicRecord per calendar day (UTC), then deletes the
// originals from BucketCommitments. Returns (deleted, digests, err).
//
// Digest IDs include UnixNano so a retry after a partial failure
// produces a fresh rollup rather than overwriting the prior one — the
// originals get deleted on the retry, and search recalls both summaries.
func (d *DreamRunner) digestCommitments(now time.Time) (int, int, error) {
	if d.cfg.CommitmentGrace <= 0 {
		return 0, 0, nil
	}
	cutoff := now.Add(-d.cfg.CommitmentGrace)

	// DueAt stands in for fire time — the proto has no fired_at field,
	// and the scheduler preserves DueAt when stamping Status=done.
	type entry struct {
		exposed bool
		id      string
		due     time.Time
		reason  string
		prompt  string
		owner   string
	}
	// Keyed by OWNER AND DAY, not day alone.
	//
	// A digest carries the commitments' own text — "16:00 — remind me
	// about the scan results" — so one record per day put every
	// person's reminders in one place, with no owner on it, which
	// ownedVisibility reads as readable by all. The same leak
	// consolidation had, one function over.
	type dayKeyed struct {
		owner string
		day   string
	}
	byDay := map[dayKeyed][]entry{}
	err := d.store.ForEach(BucketCommitments, func(_ string, raw []byte) error {
		var c lobslawv1.AgentCommitment
		if err := proto.Unmarshal(raw, &c); err != nil {
			return nil
		}
		// Stamped browser reminders are also chat receipts. Keep their
		// original turn association and terminal status out of digestion.
		// Digests enter the embedding outbox, which cannot retain a commitment's local-only restriction.
		if c.GetWorkRestrictions().GetLocalOnly() || c.ConnectorProvenance == turn.ProvenanceDerived || c.Status != "done" || chatCommitmentScope(&c) != "" {
			return nil
		}
		if c.DueAt == nil {
			return nil
		}
		due := c.DueAt.AsTime()
		if !due.Before(cutoff) {
			return nil
		}
		// CreatedFor when there is no Owner: an older commitment
		// predates the field, and attributing it to nobody would put
		// it back in the shared digest this grouping exists to
		// prevent.
		owner := c.Owner
		if owner == "" {
			owner = c.CreatedFor
		}
		key := dayKeyed{owner: owner, day: due.UTC().Format("2006-01-02")}
		byDay[key] = append(byDay[key], entry{
			exposed: c.UntrustedExposure,
			id:      c.Id,
			due:     due,
			reason:  c.Reason,
			prompt:  c.Params["prompt"],
			owner:   owner,
		})
		return nil
	})
	if err != nil {
		return 0, 0, fmt.Errorf("scan commitments: %w", err)
	}
	if len(byDay) == 0 {
		return 0, 0, nil
	}

	days := make([]dayKeyed, 0, len(byDay))
	for k := range byDay {
		days = append(days, k)
	}
	// Deterministic: dream runs on every node, and two orderings are
	// two different records.
	sort.Slice(days, func(i, j int) bool {
		if days[i].owner != days[j].owner {
			return days[i].owner < days[j].owner
		}
		return days[i].day < days[j].day
	})

	digested := 0
	digestsWritten := 0
	for _, key := range days {
		day, es := key.day, byDay[key]
		sort.Slice(es, func(i, j int) bool { return es[i].due.Before(es[j].due) })

		exposed := false
		var lines strings.Builder
		fmt.Fprintf(&lines, "On %s (UTC), agent delivered %d scheduled commitment(s):\n", day, len(es))
		for _, e := range es {
			exposed = exposed || e.exposed
			label := strings.TrimSpace(e.reason)
			if label == "" {
				label = truncatePrompt(e.prompt, maxReminderLabelRunes)
			}
			if label == "" {
				label = placeholderCommitmentLabel
			}
			fmt.Fprintf(&lines, "- %s — %s\n", e.due.UTC().Format("15:04"), label)
		}

		digest := &lobslawv1.EpisodicRecord{
			UntrustedExposure:   exposed,
			ConnectorProvenance: turn.ProvenanceClean,
			// The owner is in the id as well as the field: two people
			// with commitments on the same day would otherwise write
			// the same key within one nanosecond of each other and one
			// digest would silently replace the other.
			Id:         fmt.Sprintf("commitment-digest-%s-%s-%d", key.owner, day, now.UnixNano()),
			Event:      fmt.Sprintf("commitment digest %s: %d delivered", day, len(es)),
			Context:    lines.String(),
			Importance: reminderImportance,
			Timestamp:  timestamppb.New(now),
			Tags:       []string{"commitment-history", "commitment-digest"},
			Retention:  lobslawv1.Retention_RETENTION_LONG_TERM,
			// Inherited, for the reason a consolidation inherits: a
			// digest of somebody's reminders is as private as they are.
			Owner:      key.owner,
			Visibility: ownedVisibility(key.owner),
		}
		if err := d.applyEntry(&lobslawv1.LogEntry{
			Op:      lobslawv1.LogOp_LOG_OP_PUT,
			Id:      digest.Id,
			Payload: &lobslawv1.LogEntry_EpisodicRecord{EpisodicRecord: digest},
		}); err != nil {
			return digested, digestsWritten, fmt.Errorf("write digest %s: %w", day, err)
		}
		digestsWritten++

		// Delete originals only after the digest write succeeds, so a
		// mid-pass crash leaves the originals intact and the next run
		// rebuilds the rollup.
		for _, e := range es {
			if err := d.applyEntry(&lobslawv1.LogEntry{
				Op:      lobslawv1.LogOp_LOG_OP_DELETE,
				Id:      e.id,
				Payload: &lobslawv1.LogEntry_Commitment{Commitment: &lobslawv1.AgentCommitment{Id: e.id}},
			}); err != nil {
				return digested, digestsWritten, fmt.Errorf("delete commitment %s: %w", e.id, err)
			}
			digested++
		}
	}
	return digested, digestsWritten, nil
}

// truncatePrompt clips a stored commitment prompt to a human-friendly
// length for digest summaries. Strips the leading "This commitment
// was scheduled by user in telegram chat ..." preamble that
// commitment_create injects, since the digest is always episodic and
// the chat-targeting metadata is noise in the summary.
func truncatePrompt(prompt string, max int) string {
	p := strings.TrimSpace(prompt)
	if idx := strings.Index(p, "Your task: "); idx >= 0 {
		p = strings.TrimSpace(p[idx+len("Your task: "):])
	}
	if max > 0 && len(p) > max {
		p = textutil.Truncate(p, "…", max)
	}
	return p
}

func (d *DreamRunner) applyEntry(e *lobslawv1.LogEntry) error {
	if d.raft == nil {
		return fmt.Errorf("dream: raft stack not wired")
	}
	data, err := proto.Marshal(e)
	if err != nil {
		return fmt.Errorf("marshal log entry: %w", err)
	}
	resp, err := d.raft.ApplyLeaderOnly(data, applyTimeout)
	if err != nil {
		return fmt.Errorf("raft apply: %w", err)
	}
	if fsmErr, ok := resp.(error); ok && fsmErr != nil {
		return fmt.Errorf("fsm apply: %w", fsmErr)
	}
	return nil
}

// SetPinnedStore wires the always-on memory store, enabling Dream's
// pinned consolidation pass.
//
// Separate from the constructor for the same reason SetSummarizer is:
// the store is built later in the boot order than the runner, and a
// constructor argument would force one of them to move.
func (d *DreamRunner) SetPinnedStore(p *PinnedStore) { d.pinned = p }

// groupByOwner splits candidates so each consolidation covers exactly
// one principal.
//
// Deterministic order, because two records written in a different
// order are two different bytes and dream runs on every node.
func groupByOwner(candidates []scoredRecord) [][]scoredRecord {
	byOwner := map[string][]scoredRecord{}
	var owners []string
	for _, c := range candidates {
		o := c.record.GetOwner()
		if _, seen := byOwner[o]; !seen {
			owners = append(owners, o)
		}
		byOwner[o] = append(byOwner[o], c)
	}
	sort.Strings(owners)
	out := make([][]scoredRecord, 0, len(owners))
	for _, o := range owners {
		out = append(out, byOwner[o])
	}
	return out
}

// strictestVisibility picks the least permissive visibility among the
// sources.
//
// Least permissive rather than most: a summary is only as shareable as
// the most private thing in it, and every other rule leaks the
// difference.
func strictestVisibility(candidates []scoredRecord) lobslawv1.Visibility {
	strictest := lobslawv1.Visibility_VISIBILITY_UNSPECIFIED
	for _, c := range candidates {
		v := c.record.GetVisibility()
		if v == lobslawv1.Visibility_VISIBILITY_UNSPECIFIED {
			continue
		}
		// PRIVATE is stricter than SHARED, and the enum does not
		// order them that way, so this is a decision rather than a
		// comparison.
		if v == lobslawv1.Visibility_VISIBILITY_PRIVATE {
			return v
		}
		strictest = v
	}
	return strictest
}
