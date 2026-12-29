package compute

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/promptguard"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// Compaction defaults.
const (
	// DefaultCompactKeepMessages is how many recent messages stay
	// verbatim. Compaction only ever considers what is older than
	// this, so the model always has the immediate exchange in full
	// even right after a compaction runs.
	DefaultCompactKeepMessages = 40
	// DefaultCompactTriggerTokens is how much aged-out material must
	// accumulate before a summariser call is worth making. Too low
	// and every turn pays for an LLM round-trip to fold in two
	// messages; too high and the tail budget drops content before
	// the summary ever captures it.
	DefaultCompactTriggerTokens = 1500
	// DefaultCompactMaxSummaryTokens caps the summary itself. It is
	// prepended to every subsequent turn, so an unbounded summary
	// just recreates the problem it exists to solve.
	DefaultCompactMaxSummaryTokens = 600
	// A summary rides on every later turn. Allow detail on larger models while bounding that recurring cost.
	summaryWindowDivisor    = 40
	minDerivedSummaryTokens = 256
	maxDerivedSummaryTokens = 8000
	// Tool excerpts scale at two thirds of the summary token allowance to bound each result's input cost.
	toolExcerptNumerator      = 2
	toolExcerptDenominator    = 3
	minDerivedToolResultBytes = 256
	maxDerivedToolResultBytes = 4096
	// Leave the remaining fitted prompt budget for new turns and bursts of tool evidence.
	compactPromptPercent = 70
)

// ConversationSummarizer folds an aged-out span of conversation into
// a running summary. Separate from memory.Summarizer, which
// consolidates episodic records and also returns an embedding —
// different inputs, different output, no useful shared shape.
type ConversationSummarizer interface {
	// SummarizeConversation returns the new running summary. prior
	// is the existing summary ("" on first compaction); msgs are the
	// messages aging out of verbatim replay.
	SummarizeConversation(ctx context.Context, prior string, msgs []Message) (string, error)
}

// SessionSummaryStore is the slice of the session store compaction
// needs. Narrow on purpose so internal/compute doesn't take a
// dependency on the whole memory service, and so tests can fake it.
type SessionSummaryStore interface {
	// Pending returns a consistent snapshot of the index and its uncovered rows.
	Pending(ctx context.Context, ref turn.SessionKey) (*pb.SessionRecord, []Message, error)
	PutSummary(ctx context.Context, ref turn.SessionKey, expected *pb.SessionRecord, summary string, throughSeq uint64, provenance pb.ConnectorProvenance, exposed bool) error
	// PutSummaryTitle sets the first title only while its source summary is current.
	PutSummaryTitle(ctx context.Context, ref turn.SessionKey, source *pb.SessionRecord, through uint64, title string) error
}

// CompactorConfig tunes when and how hard compaction runs.
type CompactorConfig struct {
	Replay            ContextBudget
	RetentionMessages int
	KeepMessages      int
	TriggerTokens     int
	MaxSummaryTokens  int
	// UsePromptPressure allows the last turn's prompt usage to trigger an earlier fold.
	UsePromptPressure bool
	// Titler names the conversation from its summary. Nil leaves
	// sessions untitled — searchable, just not labelled.
	Titler Titler
	Logger *slog.Logger
}

// CompactionSettings resolves omitted lengths against the summariser's window.
func CompactionSettings(cfg config.ContextConfig, window int) (CompactorConfig, SummarizerConfig) {
	compact := CompactorConfig{Replay: ContextBudgetFromConfig(cfg), UsePromptPressure: cfg.CompactTriggerTokens == nil}
	if cfg.CompactKeepMessages != nil {
		compact.KeepMessages = *cfg.CompactKeepMessages
	}
	if cfg.CompactTriggerTokens != nil {
		compact.TriggerTokens = *cfg.CompactTriggerTokens
	}
	summary := SummarizerConfig{ExtraInstructions: cfg.CompactInstructions}
	if cfg.CompactMaxSummaryTokens != nil {
		compact.MaxSummaryTokens = *cfg.CompactMaxSummaryTokens
	} else if window > 0 {
		compact.MaxSummaryTokens = min(maxDerivedSummaryTokens, max(minDerivedSummaryTokens, window/summaryWindowDivisor))
	}
	summary.MaxSummaryTokens = compact.MaxSummaryTokens
	if cfg.CompactToolResultBytes != nil {
		summary.ToolResultBytes = *cfg.CompactToolResultBytes
	} else if window > 0 {
		tokens := compact.MaxSummaryTokens
		if tokens <= 0 {
			tokens = DefaultCompactMaxSummaryTokens
		}
		excerpt := min(tokens, maxDerivedSummaryTokens) * toolExcerptNumerator / toolExcerptDenominator
		summary.ToolResultBytes = min(maxDerivedToolResultBytes, max(minDerivedToolResultBytes, excerpt))
	}
	return compact, summary
}

// Compactor folds the old end of a conversation into a running
// summary so long threads degrade gracefully instead of losing their
// beginning outright.
//
// It composes the two layers the memory design keeps apart: the store
// is deterministic and never calls an LLM; the summariser is
// interpretive and never writes. The Compactor is the caller that
// orchestrates both.
type Compactor struct {
	store      SessionSummaryStore
	summarizer ConversationSummarizer
	titler     Titler
	log        *slog.Logger

	replay            ContextBudget
	retentionMessages int
	keepMessages      int
	triggerTokens     int
	maxSummaryTokens  int
	usePromptPressure bool
}

// NewCompactor returns nil when either dependency is missing — a
// deployment without a summariser or a session store simply doesn't
// compact, and callers treat nil as "feature off" rather than
// branching on config.
func NewCompactor(store SessionSummaryStore, summarizer ConversationSummarizer, cfg CompactorConfig) *Compactor {
	if store == nil || summarizer == nil {
		return nil
	}
	c := &Compactor{
		store:             store,
		summarizer:        summarizer,
		titler:            cfg.Titler,
		log:               cfg.Logger,
		replay:            cfg.Replay,
		retentionMessages: cfg.RetentionMessages,
		keepMessages:      cfg.KeepMessages,
		triggerTokens:     cfg.TriggerTokens,
		maxSummaryTokens:  cfg.MaxSummaryTokens,
		usePromptPressure: cfg.UsePromptPressure,
	}
	if c.log == nil {
		c.log = slog.Default()
	}
	if c.keepMessages <= 0 {
		c.keepMessages = DefaultCompactKeepMessages
	}
	if c.triggerTokens <= 0 {
		c.triggerTokens = DefaultCompactTriggerTokens
	}
	if c.maxSummaryTokens <= 0 {
		c.maxSummaryTokens = DefaultCompactMaxSummaryTokens
	}
	return c
}

// MaybeCompact summarises whatever has aged past the verbatim window,
// if there's enough of it to be worth an LLM call. Safe to call after
// every turn; most calls do nothing.
//
// Returns true when a compaction actually ran.
func (c *Compactor) MaybeCompact(ctx context.Context, key turn.SessionKey) (bool, error) {
	if c == nil {
		return false, nil
	}
	rec, history, err := c.store.Pending(ctx, key)
	if err != nil {
		return false, fmt.Errorf("compact: read pending: %w", err)
	}
	if rec == nil || len(history) == 0 {
		return false, nil
	}
	// The record's sticky local-only marker binds fold roles, whatever the caller's context allows.
	if rec.GetLocalOnly() {
		ctx = turn.WithRestrictions(ctx, &pb.WorkRestrictions{LocalOnly: true})
	}
	floor, err := turn.RoutingFloorWire(rec.GetRoutingFloor())
	if err != nil {
		return false, turn.ErrInvalidFloor
	}
	// The snapshot's floor binds both the summary and its title after the triggering job ends.
	ctx = turn.WithRoutingFloor(ctx, turn.StrongerFloor(turn.RoutingFloorFrom(ctx), floor))
	usage := turn.ContextUsageFrom(ctx)
	replay := c.replay.forWindow(usageWindow(usage))
	plan := replay.planHistory(history)
	cut := plan.tailCut(replay.TailTokens)
	// Retention and the replay target can both require a fold earlier than
	// the normal aged-out trigger. Neither cuts through a group.
	retentionCut := 0
	if c.retentionMessages > 0 && len(history) > c.retentionMessages {
		retentionCut = plan.groupStart(len(history) - max(1, c.retentionMessages/2))
	}
	aged, agedTokens := plan.prefix(len(history) - c.keepMessages)
	if agedTokens < c.triggerTokens && !(c.usePromptPressure && promptUnderPressure(usage)) {
		aged = 0
	}
	end := max(cut, aged, retentionCut)
	if end == 0 {
		return false, nil
	}
	msgs := history[:end]
	through := msgs[len(msgs)-1].Seq
	prior, provenance, exposed := rec.Summary, rec.ConnectorProvenance, rec.UntrustedExposure
	summary, err := c.summarizer.SummarizeConversation(ctx, prior, msgs)
	if errors.Is(err, ErrSummaryWithheld) {
		c.log.Debug("compact: summary withheld; session left untouched", "channel", key.Channel, "channel_id", key.ChannelID)
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("compact: summarize: %w", err)
	}
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return false, errors.New("compact: summariser returned nothing")
	}
	summary = truncateToTokens(summary, c.maxSummaryTokens)

	// Scanned before it is stored, because a summary is replayed into
	// every later turn of this conversation.
	//
	// The inputs are delimited and neutralised now, and the summariser
	// is told what the delimiters mean — but it is a model, and a
	// model can be talked round. This is the last point where a
	// summary that absorbed an instruction is still one object we can
	// look at, rather than something the next fifty turns read as
	// history. Logged rather than refused: dropping the summary loses
	// the conversation, and an operator who can see the finding can
	// act on it.
	if f, ok := promptguard.Suspicious(summary); ok {
		c.log.Warn("compact: the summary looks like it absorbed an injection; "+
			"it is stored, and every later turn of this conversation will read it",
			"channel", key.Channel,
			"channel_id", key.ChannelID,
			"finding", f.String())
	}

	// Folded tool calls may no longer be retained, so the summary must carry their marker.
	provenance = turn.CombineProvenance(provenance, turn.MessagesProvenance(msgs))
	if err := c.store.PutSummary(ctx, key, rec, summary, through, provenance, exposed || turn.MessagesExposure(msgs)); err != nil {
		return false, fmt.Errorf("compact: store summary: %w", err)
	}
	c.log.Info("session compacted",
		"channel", key.Channel,
		"channel_id", key.ChannelID,
		"messages_folded", len(msgs),
		"tokens_folded", estimateMessages(plan.messages[:end]),
		"through_seq", through,
		"summary_bytes", len(summary))

	c.maybeTitle(ctx, key, rec, through, summary)
	return true, nil
}

func usageWindow(usage *turn.ContextUsage) int {
	if usage == nil {
		return 0
	}
	return usage.WindowTokens
}

func promptUnderPressure(usage *turn.ContextUsage) bool {
	if usage == nil {
		return false
	}
	budget := contextUsableTokens(usage.WindowTokens, usage.ReserveTokens)
	return budget > 0 && usage.PromptTokens*100 >= budget*compactPromptPercent
}

// maybeTitle names a conversation once, on its first compaction.
//
// Titling rides on compaction rather than having its own trigger
// because the summary is exactly the input a title needs, and a
// conversation long enough to compact is long enough to be worth
// finding again. Re-titling on every compaction would spend a call
// per compaction to churn a label nobody asked to change.
//
// Failure is logged and swallowed: an untitled session is a cosmetic
// loss, and the compaction that preceded it already succeeded.
func (c *Compactor) maybeTitle(ctx context.Context, key turn.SessionKey, source *pb.SessionRecord, through uint64, summary string) {
	if c.titler == nil || strings.TrimSpace(source.Title) != "" {
		return
	}
	title, err := c.titler.Title(ctx, summary)
	if err != nil {
		c.log.Warn("session: titling failed; conversation stays untitled", "err", err)
		return
	}
	if title == "" {
		return
	}
	if err := c.store.PutSummaryTitle(ctx, key, source, through, title); err != nil {
		c.log.Warn("session: storing title failed", "err", err)
		return
	}
	c.log.Info("session titled",
		"channel", key.Channel, "channel_id", key.ChannelID, "title", title)
}

// truncateToTokens clips a summary that came back longer than asked
// for. Models overshoot length instructions routinely, and an
// oversized summary is charged on every subsequent turn.
func truncateToTokens(s string, maxTokens int) string {
	maxBytes := maxTokens * estimatedBytesPerToken
	if len(s) <= maxBytes {
		return s
	}
	// Cut at a sentence boundary where one is close to the limit, so
	// the summary doesn't end mid-word.
	cut := truncateAtRune(s, maxBytes)
	if i := strings.LastIndexAny(cut, ".!?\n"); i > maxBytes/2 {
		return cut[:i+1]
	}
	return cut + "…"
}
