package memory

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/turn"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// sessionApplyTimeout bounds raft.Apply for a session append. Larger
// than channel state's because a turn's payload is bigger (every tool
// result from the turn rides along), but still short enough that a
// wedged raft doesn't hold a user's reply hostage — the gateway
// degrades to its in-memory buffer when this fails.
const sessionApplyTimeout = 5 * time.Second

const (
	sessionCatchUpTimeout = 500 * time.Millisecond
	sessionCatchUpPoll    = 20 * time.Millisecond
)

// Retention counts storage rows. Each tool call and result consumes a row in
// addition to the user and assistant messages. The grace multiplier bounds
// storage while compaction works through uncovered rows.
const (
	DefaultSessionMaxMessages       = 200
	sessionRetentionGraceMultiplier = 2
	// sessionSeqWidth zero-pads sequence numbers in message keys so
	// bbolt's lexical key order matches numeric sequence order. 20
	// digits covers the full uint64 range, so ordering never breaks.
	sessionSeqWidth = 20
)

// ErrNotLeader is returned by session writes attempted on a follower.
// Callers that can degrade (the gateway's in-memory buffer) check for
// it and continue; callers that can't surface it.
var ErrNotLeader = errors.New("memory: not the raft leader")

// TranscriptMessage is the package-local shape of one conversation
// message. Deliberately duplicated from compute.Message rather than
// imported: internal/compute already depends on internal/memory (the
// context engine reads the store), so the reverse import would cycle.
// A thin adapter wires the two at the gateway boundary, the same way
// EpisodicTurn does.
type TranscriptMessage struct {
	Approvals           []*lobslawv1.ConsoleConfirmation `json:"-"`
	Seq                 uint64                           `json:"-"`
	UntrustedExposure   bool                             `json:"-"`
	ConnectorProvenance lobslawv1.ConnectorProvenance    `json:"-"`
	TurnID              string
	Role                string
	Content             string
	ToolCalls           []TranscriptToolCall
	ToolCallID          string
}

// TranscriptToolCall mirrors compute.ToolCall.
type TranscriptToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// SessionRef identifies one conversation.
type SessionRef struct {
	Channel   string
	ChannelID string
	// UserID is recorded on the index record so a later "show me my
	// conversations" can filter without decoding transcripts. Only
	// read on session creation; an established session keeps the
	// user it was opened with.
	UserID string
}

// SessionService reads the local transcript and writes through Raft. Edits
// that compute replacement keys must run on the leader.
type SessionService struct {
	raft        *RaftNode
	store       *Store
	maxMessages int

	// Serialise plans on this service. The replicated comparison handles
	// writers on other services and nodes.
	writeMu sync.Mutex
}

// SessionConfig tunes the service. Zero values take the defaults.
type SessionConfig struct {
	// MaxMessages is the target retention per session. Uncovered rows get
	// extra room for compaction. <= 0 takes DefaultSessionMaxMessages.
	MaxMessages int
}

// NewSessionService wires the service against an existing Raft +
// Store. A nil raft leaves reads working and writes failing, matching
// ChannelStateService's asymmetry.
func NewSessionService(raft *RaftNode, store *Store, cfg SessionConfig) *SessionService {
	maxMessages := cfg.MaxMessages
	if maxMessages <= 0 {
		maxMessages = DefaultSessionMaxMessages
	}
	return &SessionService{raft: raft, store: store, maxMessages: maxMessages}
}

// sessionID composes the bucket key. Neither component may contain
// ':' — the separator has to stay unambiguous because message keys
// nest another one underneath it. Same rule as channelStateKey.
func sessionID(channel, channelID string) (string, error) {
	if channel == "" {
		return "", errors.New("session: channel required")
	}
	if channelID == "" {
		return "", errors.New("session: channel_id required")
	}
	for _, s := range []string{channel, channelID} {
		if strings.ContainsRune(s, ':') {
			return "", fmt.Errorf("session: %q must not contain ':'", s)
		}
	}
	return channel + ":" + channelID, nil
}

// sessionMessagePrefix is the key range holding one session's
// transcript. The trailing ':' matters: without it session "rest:1"
// would also match "rest:10"'s messages.
func sessionMessagePrefix(id string) string {
	return id + ":"
}

// sessionMessageKey is prefix + zero-padded seq.
func sessionMessageKey(id string, seq uint64) string {
	return fmt.Sprintf("%s%0*d", sessionMessagePrefix(id), sessionSeqWidth, seq)
}

// Load returns the retained transcript in order, oldest first. A
// session that has never been written returns (nil, nil) — an absent
// conversation is not an error, it's a new one.
func (s *SessionService) Load(ctx context.Context, ref SessionRef) ([]TranscriptMessage, error) {
	return s.LoadTail(ctx, ref, 0)
}

// LoadTail returns at most the last n messages of the transcript,
// oldest first. n <= 0 means everything retained.
//
// Tail rather than head: when a caller can only afford part of a
// conversation, the recent part is the part that matters. Callers
// wanting a specific window can read the whole thing and slice.
func (s *SessionService) LoadTail(_ context.Context, ref SessionRef, n int) ([]TranscriptMessage, error) {
	if s.store == nil {
		return nil, errors.New("session: store not wired")
	}
	id, err := sessionID(ref.Channel, ref.ChannelID)
	if err != nil {
		return nil, err
	}
	var out []TranscriptMessage
	err = s.store.ForEachPrefix(BucketSessionMessages, sessionMessagePrefix(id),
		func(key string, raw []byte) error {
			var msg lobslawv1.SessionMessage
			if err := proto.Unmarshal(raw, &msg); err != nil {
				return fmt.Errorf("session: unmarshal %s: %w", key, err)
			}
			out = append(out, fromProtoMessage(&msg))
			return nil
		})
	if err != nil {
		return nil, err
	}
	if n > 0 && len(out) > n {
		out = out[len(out)-n:]
	}
	return out, nil
}

// Transcript is a conversation prepared for a turn: the running
// summary of everything already compacted, plus the messages that
// are still replayed verbatim.
type Transcript struct {
	RoutingFloor        string                        `json:"-"`
	LocalOnly           bool                          `json:"-"`
	Record              *lobslawv1.SessionRecord      `json:"-"`
	UntrustedExposure   bool                          `json:"-"`
	ConnectorProvenance lobslawv1.ConnectorProvenance `json:"-"`
	SummarisedTurnIDs   []string
	// Summary covers messages up to SummaryThroughSeq. Empty when
	// the conversation has never needed compacting.
	Summary string
	// SummaryThroughSeq is the highest sequence the summary covers.
	SummaryThroughSeq uint64
	// Messages are the verbatim tail — everything after
	// SummaryThroughSeq, oldest first.
	Messages []TranscriptMessage
	// NextSeq is the sequence the next appended message will take.
	// Callers use it to decide what is eligible for compaction.
	NextSeq uint64
	// Title is the conversation's generated label, empty until one
	// has been produced.
	Title string
}

// LoadTranscript returns the summary plus the messages after it.
//
// Summarised messages are deliberately NOT replayed — the summary
// stands in for them. Replaying both would pay for the same content
// twice and invite the model to treat one as a correction of the
// other.
func (s *SessionService) LoadTranscript(ctx context.Context, ref SessionRef) (*Transcript, error) {
	if s.store == nil {
		return nil, errors.New("session: store not wired")
	}
	id, err := sessionID(ref.Channel, ref.ChannelID)
	if err != nil {
		return nil, err
	}
	out := &Transcript{ConnectorProvenance: turn.ProvenanceClean}
	// Read the index and rows in one snapshot so a concurrent reset or append
	// cannot pair a summary from one generation with rows from another.
	err = s.store.view(func(tx *bolt.Tx) error {
		raw := tx.Bucket([]byte(BucketSessions)).Get([]byte(id))
		if raw == nil {
			return nil
		}
		data, err := s.store.openStored(nil, raw)
		if err != nil {
			return err
		}
		rec := new(lobslawv1.SessionRecord)
		if err := proto.Unmarshal(data, rec); err != nil {
			return err
		}
		out.Record = rec
		out.LocalOnly = rec.LocalOnly
		out.RoutingFloor = rec.RoutingFloor
		out.UntrustedExposure = rec.UntrustedExposure
		out.ConnectorProvenance = rec.ConnectorProvenance
		out.Summary = rec.Summary
		out.SummaryThroughSeq = rec.SummaryThroughSeq
		out.NextSeq = rec.NextSeq
		out.Title = rec.Title

		prefix := []byte(sessionMessagePrefix(id))
		cursor := tx.Bucket([]byte(BucketSessionMessages)).Cursor()
		var buf []byte
		for key, raw := cursor.Seek(prefix); bytes.HasPrefix(key, prefix); key, raw = cursor.Next() {
			if err := ctx.Err(); err != nil {
				return err
			}
			buf, err = s.store.openStored(buf, raw)
			if err != nil {
				return err
			}
			var msg lobslawv1.SessionMessage
			if err := proto.Unmarshal(buf, &msg); err != nil {
				return fmt.Errorf("session: unmarshal %s: %w", key, err)
			}
			if msg.Seq <= rec.SummaryThroughSeq {
				out.SummarisedTurnIDs = append(out.SummarisedTurnIDs, msg.TurnId)
			} else {
				out.Messages = append(out.Messages, fromProtoMessage(&msg))
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// LoadRange returns the messages in (afterSeq, throughSeq], oldest
// first. Used by compaction to read exactly the span that is aging
// out of verbatim replay.
func (s *SessionService) LoadRange(_ context.Context, ref SessionRef, afterSeq, throughSeq uint64) ([]TranscriptMessage, error) {
	if s.store == nil {
		return nil, errors.New("session: store not wired")
	}
	id, err := sessionID(ref.Channel, ref.ChannelID)
	if err != nil {
		return nil, err
	}
	if afterSeq >= throughSeq {
		return nil, nil
	}
	var out []TranscriptMessage
	// Ordered sequence keys keep unrelated message bodies out of decryption and decoding.
	err = s.store.ForEachRange(BucketSessionMessages, sessionMessageKey(id, afterSeq+1), sessionMessageKey(id, throughSeq),
		func(key string, raw []byte) error {
			var msg lobslawv1.SessionMessage
			if err := proto.Unmarshal(raw, &msg); err != nil {
				return fmt.Errorf("session: unmarshal %s: %w", key, err)
			}
			if msg.Seq <= afterSeq || msg.Seq > throughSeq {
				return nil
			}
			out = append(out, fromProtoMessage(&msg))
			return nil
		})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SummaryWritesEnabled keeps conditional folds off mixed-version clusters.
func (s *SessionService) SummaryWritesEnabled() bool {
	if s.store == nil {
		return false
	}
	state, err := s.store.ContractState()
	return err == nil && state.Active >= contractSessionCAS
}

// PutSummary commits only against the snapshot that provided the fold input.
func (s *SessionService) PutSummary(ctx context.Context, ref SessionRef, expected *lobslawv1.SessionRecord, summary string, throughSeq uint64, provenance lobslawv1.ConnectorProvenance, exposed bool) error {
	if s.store == nil {
		return errors.New("session: store not wired")
	}
	id, err := sessionID(ref.Channel, ref.ChannelID)
	if err != nil {
		return err
	}
	if s.raft == nil {
		return fmt.Errorf("%w: raft not wired", ErrNotLeader)
	}
	if expected == nil || expected.Id != id || throughSeq <= expected.SummaryThroughSeq || throughSeq >= expected.NextSeq {
		return ErrClaimConflict
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	rec, err := s.loadRecord(id)
	if err != nil {
		return err
	}
	if !proto.Equal(expected, rec) {
		return ErrClaimConflict
	}
	now := timestamppb.Now()
	rec.UntrustedExposure = rec.UntrustedExposure || exposed
	rec.ConnectorProvenance = turn.CombineProvenance(rec.ConnectorProvenance, provenance)
	rec.Summary = summary
	rec.SummaryThroughSeq = throughSeq
	rec.SummaryUpdatedAt = now
	rec.UpdatedAt = now
	return s.writeSession(ctx, &lobslawv1.SessionAppendRecord{Session: rec, ExpectedSession: expected}, false)
}

func (s *SessionService) writeSession(ctx context.Context, appendRecord *lobslawv1.SessionAppendRecord, leaderOnly bool) error {
	entry := &lobslawv1.LogEntry{
		Op:      lobslawv1.LogOp_LOG_OP_PUT,
		Id:      appendRecord.Session.Id,
		Payload: &lobslawv1.LogEntry_SessionAppend{SessionAppend: appendRecord},
	}
	data, err := proto.Marshal(entry)
	if err != nil {
		return fmt.Errorf("session: marshal: %w", err)
	}
	apply := s.raft.ApplyOrForward
	if leaderOnly {
		apply = s.raft.ApplyContext
	}
	result, err := apply(ctx, data, sessionApplyTimeout)
	if err != nil {
		return fmt.Errorf("session: raft apply: %w", err)
	}
	if rejected, ok := result.(error); ok {
		return fmt.Errorf("session: raft apply: %w", rejected)
	}
	return nil
}

// Append records the messages a turn produced and returns the
// resulting index record.
//
// Trimming happens here, on the leader, and the evictions ride along
// inside the raft entry — see SessionAppendRecord's comment for why
// the FSM must not recompute them.
//
// System messages are dropped: promptgen rebuilds the system prompt
// every turn from live state, so a persisted copy would be stale the
// moment SOUL or the tool list changed.
func (s *SessionService) Append(ctx context.Context, ref SessionRef, turnID string, msgs []TranscriptMessage) (*lobslawv1.SessionRecord, error) {
	return s.appendTurn(ctx, ref, turnID, msgs, false)
}

// Supersede replaces every message of turnID with msgs in one append entry (R40).
func (s *SessionService) Supersede(ctx context.Context, ref SessionRef, turnID string, msgs []TranscriptMessage) (*lobslawv1.SessionRecord, error) {
	if turnID == "" {
		return nil, errors.New("session: supersede requires turn_id")
	}
	return s.appendTurn(ctx, ref, turnID, msgs, true)
}

func (s *SessionService) appendTurn(ctx context.Context, ref SessionRef, turnID string, msgs []TranscriptMessage, supersede bool) (*lobslawv1.SessionRecord, error) {
	if s.store == nil {
		return nil, errors.New("session: store not wired")
	}
	id, err := sessionID(ref.Channel, ref.ChannelID)
	if err != nil {
		return nil, err
	}
	if s.raft == nil {
		return nil, fmt.Errorf("%w: raft not wired", ErrNotLeader)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	conditional := s.SummaryWritesEnabled()
	rec, err := s.loadRecord(id)
	if err != nil {
		return nil, err
	}
	written, err := s.appendSnapshot(ctx, ref, id, turnID, msgs, supersede, conditional, rec)
	if err == nil || ctx.Err() != nil {
		return written, err
	}
	// Retry only definite rejections. An unavailable leader may have
	// committed the turn before its response was lost.
	conflict := errors.Is(err, ErrClaimConflict)
	legacyRejected := errors.Is(err, ErrProposalRefused) || errors.Is(err, ErrForwardRejected)
	if !conflict && (conditional || !legacyRejected) {
		return nil, err
	}
	fresh, retry := s.retryAppendSnapshot(ctx, id, rec, conditional)
	if retry {
		return s.appendSnapshot(ctx, ref, id, turnID, msgs, supersede, true, fresh)
	}
	return nil, err
}

// A forwarded conflict is resolved on the leader before the follower
// necessarily sees the winning write. Give the local view a bounded
// chance to advance before replanning once, within the same conversation.
func (s *SessionService) retryAppendSnapshot(ctx context.Context, id string, prior *lobslawv1.SessionRecord, conditional bool) (*lobslawv1.SessionRecord, bool) {
	wait, cancel := context.WithTimeout(ctx, sessionCatchUpTimeout)
	defer cancel()
	ticker := time.NewTicker(sessionCatchUpPoll)
	defer ticker.Stop()
	for wait.Err() == nil {
		fresh, err := s.loadRecord(id)
		if err != nil || (prior == nil) != (fresh == nil) ||
			!proto.Equal(prior.GetCreatedAt(), fresh.GetCreatedAt()) {
			return nil, false
		}
		if (conditional && !proto.Equal(prior, fresh)) || (!conditional && s.SummaryWritesEnabled()) {
			return fresh, true
		}
		if s.raft.IsLeader() {
			break
		}
		select {
		case <-wait.Done():
		case <-ticker.C:
		}
	}
	return nil, false
}

func (s *SessionService) appendSnapshot(ctx context.Context, ref SessionRef, id, turnID string, msgs []TranscriptMessage, supersede, conditional bool, rec *lobslawv1.SessionRecord) (*lobslawv1.SessionRecord, error) {
	var expected *lobslawv1.SessionRecord
	if conditional {
		expected = new(lobslawv1.SessionRecord)
		if rec != nil {
			expected = rec
		}
	}
	now := timestamppb.Now()
	if rec != nil {
		rec = proto.CloneOf(rec)
	} else {
		rec = &lobslawv1.SessionRecord{
			Id:                  id,
			Channel:             ref.Channel,
			ChannelId:           ref.ChannelID,
			UserId:              ref.UserID,
			NextSeq:             1,
			FirstSeq:            1,
			CreatedAt:           now,
			ConnectorProvenance: turn.ProvenanceClean,
		}
	}
	// Sticky marker: once a turn ran local-only the session stays so; only Forget clears it.
	rec.LocalOnly = rec.LocalOnly || turn.RestrictionsFrom(ctx).GetLocalOnly()
	floor, err := turn.RoutingFloorWire(rec.RoutingFloor)
	if err != nil {
		return nil, turn.ErrInvalidFloor
	}
	if floor = turn.StrongerFloor(floor, turn.RoutingFloorFrom(ctx)); floor.IsValid() {
		rec.RoutingFloor = floor.String()
	}
	var evict []string
	if supersede {
		if !s.raft.IsLeader() {
			return nil, ErrNotLeader
		}
		summarised := false
		err := s.store.ForEachPrefix(BucketSessionMessages, sessionMessagePrefix(id), func(key string, raw []byte) error {
			var msg lobslawv1.SessionMessage
			if err := proto.Unmarshal(raw, &msg); err != nil {
				return fmt.Errorf("session: unmarshal %s: %w", key, err)
			}
			if msg.TurnId == turnID {
				evict = append(evict, key)
				summarised = summarised || msg.Seq <= rec.SummaryThroughSeq
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		// Only a turn the summary covers (or one already trimmed away) makes the summary stale.
		if rec.Summary != "" && (summarised || len(evict) == 0) {
			rec.Summary = ""
			rec.SummaryThroughSeq = 0
			rec.SummaryUpdatedAt = nil
		}
	}
	rec.UpdatedAt = now

	out := make([]*lobslawv1.SessionMessage, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == "system" {
			continue
		}
		rec.UntrustedExposure = rec.UntrustedExposure || m.UntrustedExposure
		rec.ConnectorProvenance = turn.CombineProvenance(rec.ConnectorProvenance, m.ConnectorProvenance)
		for _, call := range m.ToolCalls {
			if turn.ConnectorTool(call.Name) {
				rec.ConnectorProvenance = turn.ProvenanceDerived
			}
		}
		out = append(out, toProtoMessage(id, rec.NextSeq, turnID, now, m))
		rec.NextSeq++
	}
	if len(out) == 0 {
		return rec, nil
	}

	evict = append(evict, s.retentionEvictions(ref, rec)...)
	// Rows evicted from this very append must never be inserted.
	out = slices.DeleteFunc(out, func(m *lobslawv1.SessionMessage) bool { return m.Seq < rec.FirstSeq })
	if err := s.writeSession(ctx, &lobslawv1.SessionAppendRecord{
		Session: rec, Messages: out, EvictKeys: evict, ExpectedSession: expected,
	}, supersede); err != nil {
		return nil, err
	}
	return rec, nil
}

// retentionEvictions gives uncovered rows another retention window for an asynchronous fold.
func (s *SessionService) retentionEvictions(ref SessionRef, rec *lobslawv1.SessionRecord) []string {
	soft := uint64(s.maxMessages)
	hard := soft * sessionRetentionGraceMultiplier
	first := rec.FirstSeq
	var evict []string
	for rec.NextSeq-rec.FirstSeq > soft {
		if rec.FirstSeq > rec.SummaryThroughSeq && rec.NextSeq-rec.FirstSeq <= hard {
			break
		}
		evict = append(evict, sessionMessageKey(rec.Id, rec.FirstSeq))
		rec.FirstSeq++
	}
	switch {
	case rec.FirstSeq > first && rec.FirstSeq-1 > rec.SummaryThroughSeq:
		slog.Warn("session: retention reached hard cap before compaction", "channel", ref.Channel,
			"first_seq", rec.FirstSeq, "summary_through_seq", rec.SummaryThroughSeq)
	case rec.NextSeq-rec.FirstSeq > soft:
		slog.Debug("session: deferring retention for compaction", "channel", ref.Channel,
			"first_seq", rec.FirstSeq, "summary_through_seq", rec.SummaryThroughSeq)
	}
	return evict
}

// Forget drops a conversation and its whole transcript. Used by
// /reset and by the user asking the agent to forget a thread.
//
// Deliberately a hard delete, not a retention downgrade: a user
// saying "forget this conversation" means the bytes go away, and
// leaving them recoverable in a lower tier would betray that.
func (s *SessionService) Forget(ctx context.Context, ref SessionRef) error {
	id, err := sessionID(ref.Channel, ref.ChannelID)
	if err != nil {
		return err
	}
	if s.raft == nil {
		return fmt.Errorf("%w: raft not wired", ErrNotLeader)
	}
	entry := &lobslawv1.LogEntry{
		Op:      lobslawv1.LogOp_LOG_OP_DELETE,
		Id:      id,
		Payload: &lobslawv1.LogEntry_Session{Session: &lobslawv1.SessionRecord{Id: id}},
	}
	data, err := proto.Marshal(entry)
	if err != nil {
		return fmt.Errorf("session: marshal: %w", err)
	}
	if _, err := s.raft.ApplyOrForward(ctx, data, sessionApplyTimeout); err != nil {
		return fmt.Errorf("session: raft apply: %w", err)
	}
	return nil
}

// List returns every session index record, unordered. Callers that
// need "the user's recent conversations" filter and sort — the set is
// small (one per live chat) so this stays cheap.
func (s *SessionService) List(_ context.Context) ([]*lobslawv1.SessionRecord, error) {
	if s.store == nil {
		return nil, errors.New("session: store not wired")
	}
	var out []*lobslawv1.SessionRecord
	err := s.store.ForEach(BucketSessions, func(key string, raw []byte) error {
		var rec lobslawv1.SessionRecord
		if err := proto.Unmarshal(raw, &rec); err != nil {
			return fmt.Errorf("session: unmarshal %s: %w", key, err)
		}
		out = append(out, &rec)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Describe returns one session's index record — its owner, title and
// counters — without decoding the transcript. (nil, nil) for a
// conversation that has never been written; callers that need to know
// who owns an address treat that as "no such conversation", not as an
// error.
func (s *SessionService) Describe(_ context.Context, ref SessionRef) (*lobslawv1.SessionRecord, error) {
	if s.store == nil {
		return nil, errors.New("session: store not wired")
	}
	id, err := sessionID(ref.Channel, ref.ChannelID)
	if err != nil {
		return nil, err
	}
	return s.loadRecord(id)
}

// loadRecord fetches the index record, returning (nil, nil) when the
// session doesn't exist yet.
func (s *SessionService) loadRecord(id string) (*lobslawv1.SessionRecord, error) {
	raw, err := s.store.Get(BucketSessions, id)
	if err != nil {
		if IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	var rec lobslawv1.SessionRecord
	if err := proto.Unmarshal(raw, &rec); err != nil {
		return nil, fmt.Errorf("session: unmarshal %s: %w", id, err)
	}
	return &rec, nil
}

func toProtoMessage(id string, seq uint64, turnID string, now *timestamppb.Timestamp, m TranscriptMessage) *lobslawv1.SessionMessage {
	msg := &lobslawv1.SessionMessage{
		SessionId:           id,
		Seq:                 seq,
		Role:                m.Role,
		UntrustedExposure:   m.UntrustedExposure,
		ConnectorProvenance: m.ConnectorProvenance,
		Content:             m.Content,
		Approvals:           m.Approvals,
		ToolCallId:          m.ToolCallID,
		TurnId:              turnID,
		Timestamp:           now,
	}
	for _, tc := range m.ToolCalls {
		msg.ToolCalls = append(msg.ToolCalls, &lobslawv1.SessionToolCall{
			Id:        tc.ID,
			Name:      tc.Name,
			Arguments: tc.Arguments,
		})
	}
	return msg
}

func fromProtoMessage(msg *lobslawv1.SessionMessage) TranscriptMessage {
	out := TranscriptMessage{
		Seq:                 msg.Seq,
		TurnID:              msg.TurnId,
		Role:                msg.Role,
		UntrustedExposure:   msg.UntrustedExposure,
		ConnectorProvenance: msg.ConnectorProvenance,
		Content:             msg.Content,
		Approvals:           msg.Approvals,
		ToolCallID:          msg.ToolCallId,
	}
	for _, tc := range msg.ToolCalls {
		out.ToolCalls = append(out.ToolCalls, TranscriptToolCall{
			ID:        tc.Id,
			Name:      tc.Name,
			Arguments: tc.Arguments,
		})
	}
	return out
}

// SessionSearchQuery filters a transcript search.
type SessionSearchQuery struct {
	// Text is matched case-insensitively against message content.
	// Required — this is search, not enumeration; List covers that.
	Text string
	// Channel, when set, restricts to one channel kind.
	Channel string
	// UserID, when set, restricts to sessions opened by that user.
	UserID string
	// Visible, when non-nil, gates which sessions are searched at
	// all. Broader than UserID: the agent's scoping rule also lets a
	// caller see the conversation they're currently in, whoever
	// opened it. Applied before Limit truncates, so a caller's own
	// results can't be displaced by hits they may not see.
	Visible func(*lobslawv1.SessionRecord) bool
	// Limit caps the number of SESSIONS returned (not messages).
	// <= 0 takes DefaultSessionSearchLimit.
	Limit int
	// SnippetsPerSession caps matching messages returned per session.
	// <= 0 takes DefaultSnippetsPerSession.
	SnippetsPerSession int
}

// SessionSearchHit is one matching conversation.
type SessionSearchHit struct {
	Session  *lobslawv1.SessionRecord
	Snippets []SessionSnippet
	// Matches is the total number of matching messages, which may
	// exceed len(Snippets).
	Matches int
	// Score is the relevance hits are ordered by, already weighted by recency.
	Score float32
}

// SessionSnippet locates one match inside a transcript.
type SessionSnippet struct {
	Seq  uint64
	Role string
	Text string
}

// Session search defaults.
const (
	DefaultSessionSearchLimit = 5
	DefaultSnippetsPerSession = 3
	// snippetContextBytes is how much of a matching message is
	// returned around the hit. Enough to judge relevance without
	// pulling a whole tool result into the agent's context.
	snippetContextBytes = 240
	// scheduledTurnWeight is what a scheduler-originated match counts for, so cron vocabulary cannot starve conversation.
	scheduledTurnWeight float32 = 0.25
	// volumeBonusPerLog is what further matching messages add per natural log of their combined score.
	volumeBonusPerLog float32 = 0.1
	// maxVolumeBonus caps that below recencyFloor−scheduledTurnWeight, so no amount of cron output outranks one full human match.
	maxVolumeBonus float32 = 0.2
)

// Turn-id prefixes the scheduler stamps on the turns it starts, which is how search tells them from a person's.
const (
	ScheduledTaskTurnPrefix = "task-"
	CommitmentTurnPrefix    = "commitment-"
	WatchTurnPrefix         = "watch-"
)

// SearchTranscripts finds conversations containing the query's terms.
//
// Lexical, not semantic: episodic memory already embeds every turn and
// answers "what do I know about X" through memory_search. What that
// cannot do is find the exact words in the exact thread — quoting a
// command, an error string, a name — which is what this is for.
// Building a second embedding pipeline over the same content would
// duplicate cost for a worse version of a capability we already have.
//
// Terms and matching are memory_search's, so CJK queries split into
// bigrams; a query with no surviving term ("ls") is matched whole.
// A session's relevance is its best message's share of the query plus a
// capped bonus for further matches, scheduler turns demoted; recency
// multiplies it.
func (s *SessionService) SearchTranscripts(ctx context.Context, q SessionSearchQuery) ([]SessionSearchHit, error) {
	if s.store == nil {
		return nil, errors.New("session: store not wired")
	}
	text := strings.TrimSpace(q.Text)
	if text == "" {
		return nil, errors.New("session: search text required")
	}
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultSessionSearchLimit
	}
	perSession := q.SnippetsPerSession
	if perSession <= 0 {
		perSession = DefaultSnippetsPerSession
	}
	needles := lexicalNeedles(transcriptTerms(text))

	records, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	var (
		hits []SessionSearchHit
		msg  messageScanEntry
		hay  []byte
		// Capped: perSession is the caller's, so the slice grows only as matches are kept.
		best = make([]snippetCandidate, 0, min(perSession, DefaultSnippetsPerSession))
	)
	skipped := 0
	for _, rec := range records {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if rec.LocalOnly && !turn.RestrictionsFrom(ctx).GetLocalOnly() {
			continue
		}
		if q.Channel != "" && rec.Channel != q.Channel {
			continue
		}
		if q.UserID != "" && rec.UserId != q.UserID {
			continue
		}
		if q.Visible != nil && !q.Visible(rec) {
			continue
		}
		hit := SessionSearchHit{Session: rec}
		var top, total float32
		best = best[:0]
		err := s.store.ForEachPrefixBytes(BucketSessionMessages, sessionMessagePrefix(rec.Id),
			func(key, raw []byte) error {
				if err := msg.decode(raw); err != nil {
					skipped++
					return nil
				}
				hay = appendLower(hay[:0], msg.content)
				matched, at, width := 0, -1, 0
				for _, n := range needles {
					if i := IndexAtWordStart(hay, n); i >= 0 {
						matched++
						if at < 0 || i < at {
							at, width = i, len(n)
						}
					}
				}
				if matched == 0 {
					return nil
				}
				score := float32(matched) / float32(len(needles))
				if msg.scheduled() {
					score *= scheduledTurnWeight
				}
				hit.Matches++
				top, total = max(top, score), total+score
				c := snippetCandidate{score: score, seq: msg.seq}
				// The window is copied only for a message that makes the cut.
				if slot := rankedSlot(best, perSession, c, compareSnippets); slot >= 0 {
					at, width = originalMatchWindow(msg.content, at, width)
					c.role, c.text = string(msg.role), snippetAround(msg.content, at, width)
					best = insertRanked(best, perSession, slot, c)
				}
				return nil
			})
		if err != nil {
			return nil, err
		}
		if hit.Matches == 0 {
			continue
		}
		hit.Score = sessionRelevance(top, total) * RecencyWeight(rec.UpdatedAt, now)
		hit.Snippets = make([]SessionSnippet, len(best))
		for i, c := range best {
			hit.Snippets[i] = SessionSnippet{Seq: c.seq, Role: c.role, Text: c.text}
		}
		hits = append(hits, hit)
	}
	if skipped > 0 {
		slog.Warn("memory: transcript search skipped undecodable messages", "skipped", skipped)
	}
	slices.SortFunc(hits, compareSessionHits)
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, nil
}

// Lowercasing changes byte widths, so snippet bounds must use original content offsets.
func originalMatchWindow(content []byte, at, width int) (int, int) {
	start, end := -1, len(content)
	for original, lowered := 0, 0; original < len(content); {
		if lowered == at {
			start = original
		}
		if lowered >= at+width {
			end = original
			break
		}
		r, size := utf8.DecodeRune(content[original:])
		original += size
		lowered += utf8.RuneLen(unicode.ToLower(r))
	}
	return start, end - start
}

// sessionRelevance is the best message's score plus a sublinear, capped bonus for the rest, so volume tilts but never dominates.
func sessionRelevance(best, total float32) float32 {
	return best + min(volumeBonusPerLog*float32(math.Log1p(float64(total-best))), maxVolumeBonus)
}

// transcriptTerms tokenises like memory_search, matching the whole query when no term survives.
func transcriptTerms(text string) []string {
	if terms := TokeniseQuery(text); len(terms) > 0 {
		return terms
	}
	return []string{strings.ToLower(text)}
}

// compareSessionHits orders by score, then the live thread, then id so equal hits never flap.
func compareSessionHits(a, b SessionSearchHit) int {
	return cmp.Or(
		cmp.Compare(b.Score, a.Score),
		b.Session.GetUpdatedAt().AsTime().Compare(a.Session.GetUpdatedAt().AsTime()),
		strings.Compare(a.Session.Id, b.Session.Id),
	)
}

// snippetCandidate is a matching message competing for one of a session's snippet slots.
type snippetCandidate struct {
	score      float32
	seq        uint64
	role, text string
}

// compareSnippets puts the best-covered message first, then the later one, which is usually the substantive mention.
func compareSnippets(a, b snippetCandidate) int {
	return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(b.seq, a.seq))
}

// SessionMessage field numbers the transcript scan reads, pinned by
// TestMessageScanEntryMatchesSessionMessageWireFormat.
const (
	messageFieldSeq     = 2
	messageFieldRole    = 3
	messageFieldContent = 4
	messageFieldTurnID  = 7
)

// messageScanEntry holds views into one message's plaintext, valid only
// inside the ForEachPrefixBytes callback that decoded it.
type messageScanEntry struct {
	role, content, turnID []byte
	seq                   uint64
}

func (m *messageScanEntry) decode(b []byte) error {
	*m = messageScanEntry{}
	for len(b) > 0 {
		f, err := nextWireField(b)
		if err != nil {
			return err
		}
		b = f.rest
		switch {
		case f.is(messageFieldSeq, protowire.VarintType):
			m.seq = f.varint
		case f.is(messageFieldRole, protowire.BytesType):
			m.role = f.bytes
		case f.is(messageFieldContent, protowire.BytesType):
			m.content = f.bytes
		case f.is(messageFieldTurnID, protowire.BytesType):
			m.turnID = f.bytes
		}
	}
	return nil
}

// scheduledTurnPrefixes are the scheduler's turn-id prefixes, converted once.
var scheduledTurnPrefixes = [][]byte{[]byte(ScheduledTaskTurnPrefix), []byte(CommitmentTurnPrefix), []byte(WatchTurnPrefix)}

// scheduled reports a message from a turn the scheduler started rather than a person.
func (m *messageScanEntry) scheduled() bool {
	return slices.ContainsFunc(scheduledTurnPrefixes, func(p []byte) bool { return bytes.HasPrefix(m.turnID, p) })
}

// snippetAround returns a window of text centred on a match, with
// ellipses where it was cut.
//
// idx is an offset into the LOWERCASED copy of content that the search
// matched against, so for text where lowercasing changes a character's
// encoded width it addresses a slightly different place in the
// original. The window is 240 bytes wide and only has to be roughly
// centred, so a few bytes of drift is invisible — but the offset is
// clamped rather than trusted, because "no lowercase mapping is ever
// wider than the character it replaces" is an assumption about the
// whole of Unicode, and being wrong about it here is a panic on a
// slice bound in the middle of a search.
//
// Boundaries are then aligned to whole characters: cutting a
// multi-byte character in half yields U+FFFD in a snippet that goes
// straight into the agent's context.
func snippetAround(content []byte, idx, matchLen int) string {
	idx = min(max(idx, 0), len(content))
	start := alignRuneStart(content, max(idx-snippetContextBytes/2, 0))
	end := alignRuneStart(content, min(idx+matchLen+snippetContextBytes/2, len(content)))
	var b strings.Builder
	b.Grow(end - start + 2*len(snippetEllipsis))
	if start > 0 {
		b.WriteString(snippetEllipsis)
	}
	b.Write(content[start:end])
	if end < len(content) {
		b.WriteString(snippetEllipsis)
	}
	return b.String()
}

// snippetEllipsis marks where a snippet was cut.
const snippetEllipsis = "…"

// alignRuneStart moves an offset back to the nearest character
// boundary. Used for both ends of a snippet: backing a start offset up
// keeps the character it landed inside, and backing an end offset up
// drops the partial character it would otherwise have cut.
func alignRuneStart(s []byte, i int) int {
	if i <= 0 {
		return 0
	}
	if i >= len(s) {
		return len(s)
	}
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return i
}

// PutTitle sets a conversation's human-readable label. Titles are
// advisory — nothing keys off them — so an empty or duplicate title
// is not an error.
func (s *SessionService) PutTitle(ctx context.Context, ref SessionRef, title string) error {
	return s.putTitle(ctx, ref, title, nil, 0)
}

// PutSummaryTitle labels the session while the fold that generated the title is current.
func (s *SessionService) PutSummaryTitle(ctx context.Context, ref SessionRef, source *lobslawv1.SessionRecord, through uint64, title string) error {
	return s.putTitle(ctx, ref, title, source, through)
}

func (s *SessionService) putTitle(ctx context.Context, ref SessionRef, title string, source *lobslawv1.SessionRecord, through uint64) error {
	if s.store == nil {
		return errors.New("session: store not wired")
	}
	id, err := sessionID(ref.Channel, ref.ChannelID)
	if err != nil {
		return err
	}
	if s.raft == nil {
		return fmt.Errorf("%w: raft not wired", ErrNotLeader)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	conditional := s.SummaryWritesEnabled()
	rec, err := s.loadRecord(id)
	if err != nil {
		return err
	}
	if rec == nil {
		return fmt.Errorf("session: %s does not exist", id)
	}
	if source != nil && (!conditional || !proto.Equal(source.CreatedAt, rec.CreatedAt) || rec.SummaryThroughSeq != through || rec.Title != "") {
		return ErrClaimConflict
	}
	var expected *lobslawv1.SessionRecord
	if conditional {
		expected = proto.CloneOf(rec)
	}
	rec.Title = strings.TrimSpace(title)
	rec.UpdatedAt = timestamppb.Now()
	return s.writeSession(ctx, &lobslawv1.SessionAppendRecord{Session: rec, ExpectedSession: expected}, false)
}
