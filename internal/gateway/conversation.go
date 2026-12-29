package gateway

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/jmylchreest/lobslaw/internal/lifecycle"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// chatHistoryDefaults chosen so a chatty user gets several rounds of
// context without blowing through the LLM context window. The cap is
// in MESSAGES not turns — a single user→assistant exchange that calls
// 4 tools produces ~10 messages (user + 5 assistants + 4 tool
// results), so 100 covers ~10 multi-tool exchanges before truncation.
// 30 minutes matches the attention span of a back-and-forth before
// context decays into a new conversation.
const (
	defaultHistoryMaxMessages = 100
	defaultHistoryTTL         = 30 * time.Minute
	compactionInterval        = 15 * time.Second
	compactionTimeout         = 90 * time.Second
)

// ErrSessionUnavailable marks a durable-store failure the channel can
// safely ride out on its in-memory cache, such as a leader-only edit
// attempted on a Raft follower.
// The node-side adapter maps memory.ErrNotLeader onto this so the
// gateway needn't import the memory package.
var ErrSessionUnavailable = errors.New("gateway: durable session store unavailable")

// SessionRef identifies one conversation to the durable store.
type SessionRef struct {
	Channel   string
	ChannelID string
	UserID    string
}

// SessionStore is the durable transcript interface. Implemented by an
// adapter over memory.SessionService; kept as a gateway-local
// interface (like ChannelStateStore) so channels stay decoupled from
// the memory package and are trivially fakeable in tests.
type SessionStore interface {
	// LoadTranscript returns the running summary plus the messages that
	// follow it. An absent conversation returns an empty transcript.
	LoadTranscript(ctx context.Context, ref SessionRef) (Transcript, error)
	// Append returns the committed position even if the local read replica is behind.
	Append(ctx context.Context, ref SessionRef, turnID string, msgs []turn.Message) (SessionPosition, error)
	Supersede(ctx context.Context, ref SessionRef, turnID string, msgs []turn.Message) error
	Forget(ctx context.Context, ref SessionRef) error
}

// Transcript is a conversation prepared for a turn.
type Transcript struct {
	Position            SessionPosition        `json:"-"`
	LocalOnly           bool                   `json:"-"`
	UntrustedExposure   bool                   `json:"-"`
	ConnectorProvenance pb.ConnectorProvenance `json:"-"`
	SummarisedTurnIDs   []string
	// Summary stands in for the compacted head of the conversation.
	// Empty until the thread is long enough to need compacting.
	Summary string
	// Messages hold the durable tail followed by any pending local replay.
	Messages        []turn.Message
	ContextOverflow *turn.ContextUsage `json:"-"`
	// unchecked marks a local fallback after the shared transcript could not be read.
	unchecked bool
}

// SessionPosition identifies a generation and its next transcript sequence.
type SessionPosition struct {
	CreatedAt time.Time
	NextSeq   uint64
}

// SessionCompactor folds aged-out conversation into the running
// summary.
type SessionCompactor interface {
	MaybeCompact(ctx context.Context, ref SessionRef) (bool, error)
}

// conversationLog is what channels actually talk to: a durable store
// fronted by an in-memory cache.
//
// Appends may be forwarded while reads use the local replica. The cache
// bridges lag or failed writes so the next turn can see recent replies.
//
// With no durable store wired at all — a gateway-only node, or a
// test — this degrades to exactly the old in-memory behaviour.
type conversationLog struct {
	durable     SessionStore
	compactor   SessionCompactor
	cache       *chatHistory
	log         *slog.Logger
	compactMu   sync.Mutex
	compactions map[string]*compactionJob
	background  *lifecycle.Group
}

// ConversationConfig tunes what a channel replays and how much the
// degraded-mode cache holds. Zero values take the defaults.
type ConversationConfig struct {
	// CacheMessages and CacheTTL size the in-memory buffer used when
	// the durable store is unavailable (typically a raft follower).
	CacheMessages int
	CacheTTL      time.Duration
	// Background runs compaction so node shutdown waits for it; nil leaves it untracked.
	Background *lifecycle.Group
}

func newConversationLog(durable SessionStore, compactor SessionCompactor, cfg ConversationConfig, logger *slog.Logger) *conversationLog {
	if logger == nil {
		logger = slog.Default()
	}
	return &conversationLog{
		durable:     durable,
		compactor:   compactor,
		cache:       newChatHistory(cfg.CacheMessages, cfg.CacheTTL),
		log:         logger,
		compactions: make(map[string]*compactionJob),
		background:  cfg.Background,
	}
}

// Load returns prior conversation context for a turn.
func (c *conversationLog) Load(ctx context.Context, ref SessionRef) Transcript {
	key := cacheKey(ref)
	if c.durable != nil {
		t, err := c.durable.LoadTranscript(ctx, ref)
		if err != nil {
			c.log.Warn("session: durable load failed; falling back to in-memory history",
				"err", err, "channel", ref.Channel, "channel_id", ref.ChannelID)
		} else {
			durableRows := len(t.Messages)
			t.Messages = c.cache.mergeTranscript(key, t)
			t.LocalOnly = c.cache.localOnly(key, t.LocalOnly)
			cached := t.Messages[durableRows:]
			t.UntrustedExposure = t.UntrustedExposure || turn.MessagesExposure(cached)
			t.ConnectorProvenance = turn.CombineProvenance(t.ConnectorProvenance, turn.MessagesProvenance(cached))
			t.ContextOverflow = c.cache.contextOverflow(key)
			return t
		}
	}
	messages := c.cache.Load(key)
	return Transcript{LocalOnly: c.cache.localOnly(key, false), Messages: messages, UntrustedExposure: turn.MessagesExposure(messages), ConnectorProvenance: turn.MessagesProvenance(messages), ContextOverflow: c.cache.contextOverflow(key), unchecked: c.durable != nil}
}

// responseContext carries a turn's token usage and the restrictions it ran under into its transcript write.
func responseContext(ctx context.Context, resp *turn.Response) context.Context {
	return turn.WithRoutingFloor(turn.WithRestrictions(turn.WithContextUsage(ctx, resp.ContextUsage), resp.WorkRestrictions), resp.RoutingFloor)
}

// Append records a turn in both tiers. Never returns an error: losing
// history is bad, but failing a turn the agent already completed —
// after tools ran and the user got a reply — is worse.
func (c *conversationLog) Append(ctx context.Context, ref SessionRef, turnID string, msgs []turn.Message) {
	c.appendTurn(ctx, ref, turnID, msgs, false)
}

func (c *conversationLog) Supersede(ctx context.Context, ref SessionRef, turnID string, msgs []turn.Message) {
	c.appendTurn(ctx, ref, turnID, msgs, true)
}

func (c *conversationLog) appendTurn(ctx context.Context, ref SessionRef, turnID string, msgs []turn.Message, supersede bool) {
	if c == nil || turn.LeaseLost(ctx) {
		return
	}
	key := cacheKey(ref)
	c.cache.recordContextUsage(key, turn.ContextUsageFrom(ctx))
	if len(msgs) == 0 {
		return
	}
	msgs = append([]turn.Message(nil), msgs...)
	for i := range msgs {
		msgs[i].TurnID = turnID
	}
	c.cache.localOnly(key, turn.RestrictionsFrom(ctx).GetLocalOnly())
	var err error
	switch {
	case supersede:
		c.cache.Replace(key, turnID, msgs)
		if c.durable != nil {
			err = c.durable.Supersede(ctx, ref, turnID, msgs)
		}
	case c.durable != nil:
		write := c.cache.appendPending(key, msgs)
		position, appendErr := c.durable.Append(ctx, ref, turnID, msgs)
		c.cache.markWritten(write, position)
		err = appendErr
	default:
		c.cache.Append(key, msgs...)
	}
	if c.durable == nil {
		return
	}
	if err != nil {
		if errors.Is(err, ErrSessionUnavailable) {
			c.log.Debug("session: not persisted (node is not the raft leader); in-memory history retained",
				"channel", ref.Channel, "channel_id", ref.ChannelID, "turn_id", turnID)
			return
		}
		c.log.Warn("session: durable append failed; in-memory history retained",
			"err", err, "channel", ref.Channel, "channel_id", ref.ChannelID, "turn_id", turnID)
		return
	}
	c.compact(ctx, ref)
}

type compactionJob struct {
	pending      bool
	usage        *turn.ContextUsage
	floor        types.TrustTier
	restrictions *pb.WorkRestrictions
}

// Keep one job per session. Appends during a fold coalesce into one
// recheck, which reads the current transcript after the cooldown.
func (c *conversationLog) compact(ctx context.Context, ref SessionRef) {
	if c.compactor == nil {
		return
	}
	key := cacheKey(ref)
	usage := turn.ContextUsageFrom(ctx)
	c.compactMu.Lock()
	defer c.compactMu.Unlock()
	if job := c.compactions[key]; job != nil {
		job.pending, job.usage = true, usage
		job.floor = turn.StrongerFloor(job.floor, turn.RoutingFloorFrom(ctx))
		job.restrictions = turn.CombineRestrictions(job.restrictions, turn.RestrictionsFrom(ctx))
		return
	}
	job := &compactionJob{floor: turn.RoutingFloorFrom(ctx), restrictions: turn.RestrictionsFrom(ctx)}
	c.compactions[key] = job
	if !c.background.Go(context.WithoutCancel(ctx), func(ctx context.Context) {
		c.runCompaction(ctx, ref, key, job, usage)
	}) {
		delete(c.compactions, key)
	}
}

func (c *conversationLog) runCompaction(ctx context.Context, ref SessionRef, key string, job *compactionJob, usage *turn.ContextUsage) {
	defer func() {
		c.compactMu.Lock()
		defer c.compactMu.Unlock()
		if c.compactions[key] == job {
			delete(c.compactions, key)
		}
	}()
	for {
		start := time.Now()
		foldCtx, cancel := context.WithTimeout(turn.WithContextUsage(ctx, usage), compactionTimeout)
		_, err := c.compactor.MaybeCompact(foldCtx, ref)
		cancel()
		if err != nil && !errors.Is(err, ErrSessionUnavailable) && ctx.Err() == nil {
			c.log.Warn("session: compaction failed; uncovered rows remain eligible for replay",
				"err", err, "channel", ref.Channel, "channel_id", ref.ChannelID)
		}
		timer := time.NewTimer(time.Until(start.Add(compactionInterval)))
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
		timer.Stop()
		c.compactMu.Lock()
		if !job.pending || ctx.Err() != nil {
			delete(c.compactions, key)
			c.compactMu.Unlock()
			return
		}
		usage, job.pending = job.usage, false
		ctx = turn.WithRoutingFloor(turn.WithRestrictions(ctx, job.restrictions), job.floor)
		c.compactMu.Unlock()
	}
}

// Forget clears a conversation from both tiers. The cache is always
// cleared even when the durable delete fails, so a user asking to
// forget gets the immediate effect they asked for.
func (c *conversationLog) Forget(ctx context.Context, ref SessionRef) error {
	c.cache.Forget(cacheKey(ref))
	if c.durable == nil {
		return nil
	}
	return c.durable.Forget(ctx, ref)
}

// cacheKey is the in-memory bucket key. Uses the same "<channel>:<id>"
// shape as the durable store so the two tiers partition identically.
func cacheKey(ref SessionRef) string {
	return ref.Channel + ":" + ref.ChannelID
}

// chatHistory is an in-memory rolling buffer of Messages per
// conversation. Ephemeral by design — see conversationLog for how it
// relates to the durable store.
type chatHistory struct {
	mu          sync.Mutex
	buckets     map[string]*historyBucket
	maxMessages int
	ttl         time.Duration
}

type historyBucket struct {
	localOnly       bool
	messages        []cachedMessage
	position        SessionPosition
	lastUsed        time.Time
	contextOverflow *turn.ContextUsage
}

type cachedMessage struct {
	turn.Message
	// A nil write is either visible in the local transcript or cache-only.
	write *cachedWrite
}

type cachedWrite struct {
	from      uint64
	committed SessionPosition
}

func newChatHistory(maxMessages int, ttl time.Duration) *chatHistory {
	if maxMessages <= 0 {
		maxMessages = defaultHistoryMaxMessages
	}
	if ttl <= 0 {
		ttl = defaultHistoryTTL
	}
	return &chatHistory{
		buckets:     make(map[string]*historyBucket),
		maxMessages: maxMessages,
		ttl:         ttl,
	}
}

// Load returns a defensive copy of the conversation's history, or nil
// when the bucket is missing or stale. Loading also refreshes lastUsed
// so active conversations stay warm.
func (h *chatHistory) Load(key string) []turn.Message {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.evictStaleLocked()
	b, ok := h.buckets[key]
	if !ok {
		return nil
	}
	b.lastUsed = time.Now()
	return cachedMessages(b)
}

func cachedMessages(b *historyBucket) []turn.Message {
	out := make([]turn.Message, 0, len(b.messages))
	for _, m := range b.messages {
		out = append(out, m.Message)
	}
	return out
}

// Keep only the unobserved writes in the replay overlay. Once a write
// is visible, later compaction or retention must not bring it back.
func (h *chatHistory) mergeTranscript(key string, t Transcript) []turn.Message {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.evictStaleLocked()
	b := h.buckets[key]
	if b == nil {
		if t.Position.NextSeq != 0 {
			h.buckets[key] = &historyBucket{position: t.Position, lastUsed: time.Now()}
		}
		return t.Messages
	}
	if b.position.NextSeq != 0 && (t.Position.NextSeq == 0 || !b.position.CreatedAt.Equal(t.Position.CreatedAt)) {
		delete(h.buckets, key)
		return t.Messages
	}
	b.position, b.lastUsed = t.Position, time.Now()
	if t.Position.NextSeq == 0 && t.Summary == "" && len(t.Messages) == 0 {
		return cachedMessages(b)
	}
	if t.Position.NextSeq != 0 {
		// A forwarded first append can have a receipt before this replica
		// has observed any generation. Retire mismatches even in that case.
		b.messages = slices.DeleteFunc(b.messages, func(m cachedMessage) bool {
			return m.write != nil && m.write.committed.NextSeq != 0 &&
				!m.write.committed.CreatedAt.Equal(t.Position.CreatedAt)
		})
	}
	messages := t.Messages
	for i := range b.messages {
		m := &b.messages[i]
		if m.write == nil {
			continue
		}
		if m.write.visible(m.Message, t) {
			m.write = nil
		} else {
			messages = append(messages, m.Message)
		}
	}
	return messages
}

func (w *cachedWrite) visible(cached turn.Message, t Transcript) bool {
	position := w.committed
	if position.NextSeq != 0 {
		return t.Position.CreatedAt.Equal(position.CreatedAt) && t.Position.NextSeq >= position.NextSeq
	}
	// A transport error can hide a commit. A partial turn with the same ID
	// can already exist after an approval pause, so compare the message too.
	return slices.ContainsFunc(t.Messages, func(m turn.Message) bool {
		return m.Seq >= w.from && m.TurnID == cached.TurnID && m.Role == cached.Role && m.Content == cached.Content &&
			m.ToolCallID == cached.ToolCallID && slices.Equal(m.ToolCalls, cached.ToolCalls)
	})
}

// Append adds a turn's messages to the buffer, truncating the oldest
// entries once the total exceeds maxMessages. Safe to call with any
// number of messages — a single turn commonly produces user+assistant
// +tool triples.
func (h *chatHistory) Append(key string, msgs ...turn.Message) {
	if len(msgs) == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.appendLocked(key, msgs, nil)
}

func (h *chatHistory) appendPending(key string, msgs []turn.Message) *cachedWrite {
	h.mu.Lock()
	defer h.mu.Unlock()
	write := new(cachedWrite)
	if b := h.buckets[key]; b != nil {
		write.from = b.position.NextSeq
	}
	h.appendLocked(key, msgs, write)
	return write
}

func (h *chatHistory) markWritten(write *cachedWrite, position SessionPosition) {
	h.mu.Lock()
	defer h.mu.Unlock()
	write.committed = position
}

// Replace swaps a turn's messages for msgs under one lock, so no reader sees the turn missing.
func (h *chatHistory) Replace(key, turnID string, msgs []turn.Message) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if b, ok := h.buckets[key]; ok {
		b.messages = slices.DeleteFunc(b.messages, func(m cachedMessage) bool { return m.TurnID == turnID })
	}
	h.appendLocked(key, msgs, nil)
}

func (h *chatHistory) appendLocked(key string, msgs []turn.Message, write *cachedWrite) {
	b, ok := h.buckets[key]
	if !ok {
		b = &historyBucket{}
		h.buckets[key] = b
	}
	before := cachedMessages(b)
	provenance := turn.CombineProvenance(turn.MessagesProvenance(before), turn.MessagesProvenance(msgs))
	exposed := turn.MessagesExposure(before) || turn.MessagesExposure(msgs)
	for i := range msgs {
		msgs[i].UntrustedExposure = exposed
		msgs[i].ConnectorProvenance = provenance
		b.messages = append(b.messages, cachedMessage{Message: msgs[i], write: write})
	}
	if len(b.messages) > h.maxMessages {
		drop := len(b.messages) - h.maxMessages
		b.messages = slices.Delete(b.messages, 0, drop)
	}
	b.lastUsed = time.Now()
}

// Keep the most recent refusal with the cached conversation, even when
// a resumed turn stopped before it added transcript rows.
func (h *chatHistory) recordContextUsage(key string, usage *turn.ContextUsage) {
	if usage == nil || usage.Overflow == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.evictStaleLocked()
	b := h.buckets[key]
	if b == nil {
		b = &historyBucket{}
		h.buckets[key] = b
	}
	b.contextOverflow = usage
	b.lastUsed = time.Now()
}

func (h *chatHistory) contextOverflow(key string) *turn.ContextUsage {
	h.mu.Lock()
	defer h.mu.Unlock()
	if b := h.buckets[key]; b != nil && time.Since(b.lastUsed) <= h.ttl {
		return b.contextOverflow
	}
	return nil
}

// Keep the restriction with cached rows when a write fails or the read replica lags.
func (h *chatHistory) localOnly(key string, restricted bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.evictStaleLocked()
	b := h.buckets[key]
	if b == nil {
		if !restricted {
			return false
		}
		b = &historyBucket{lastUsed: time.Now()}
		h.buckets[key] = b
	}
	b.localOnly = b.localOnly || restricted
	return b.localOnly
}

// Forget drops the conversation's history.
func (h *chatHistory) Forget(key string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.buckets, key)
}

// evictStaleLocked clears buckets that haven't been touched in TTL.
// Called from the load path so idle conversations shed memory
// naturally without a background goroutine.
func (h *chatHistory) evictStaleLocked() {
	cutoff := time.Now().Add(-h.ttl)
	for id, b := range h.buckets {
		if b.lastUsed.Before(cutoff) {
			delete(h.buckets, id)
		}
	}
}

// newTurnMessages slices an Agent's resp.Messages down to just the
// messages this turn produced — the user message plus every assistant
// and tool message the loop generated — so callers append only what's
// new to the conversation.
//
// The boundary comes from the agent (resp.TurnStartIndex) rather than
// being recomputed here. The caller cannot derive it: the agent's
// ContextBudget may drop replayed history before it reaches
// resp.Messages, so "one for the system prompt plus the history I
// handed in" lands past the end of the list and silently persists
// nothing.
//
// Out-of-range indices yield nil rather than panicking — a wrong
// answer here costs a lost turn, not a crashed gateway.
func newTurnMessages(all []turn.Message, turnStart int) []turn.Message {
	if turnStart < 0 || turnStart >= len(all) {
		return nil
	}
	out := make([]turn.Message, len(all)-turnStart)
	copy(out, all[turnStart:])
	return out
}

func withoutTurn(msgs []turn.Message, turnID string) []turn.Message {
	out := make([]turn.Message, 0, len(msgs))
	for _, msg := range msgs {
		if msg.TurnID != turnID {
			out = append(out, msg)
		}
	}
	return out
}
