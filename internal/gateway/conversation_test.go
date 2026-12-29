package gateway

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestChatHistoryAppendAndLoad(t *testing.T) {
	t.Parallel()
	h := newChatHistory(20, 5*time.Minute)
	h.Append("telegram:42",
		compute.Message{Role: "user", Content: "hi"},
		compute.Message{Role: "assistant", Content: "hey"})
	got := h.Load("telegram:42")
	if len(got) != 2 {
		t.Fatalf("Load = %d; want 2", len(got))
	}
	if got[0].Role != "user" || got[1].Role != "assistant" {
		t.Errorf("order lost: %+v", got)
	}
}

func TestChatHistoryCapsAtMaxTurns(t *testing.T) {
	t.Parallel()
	h := newChatHistory(4, time.Hour)
	for range 10 {
		h.Append("telegram:1", compute.Message{Role: "user", Content: "msg"})
	}
	got := h.Load("telegram:1")
	if len(got) != 4 {
		t.Errorf("cap = %d; want 4", len(got))
	}
}

func TestChatHistoryEvictsStale(t *testing.T) {
	t.Parallel()
	h := newChatHistory(20, 10*time.Millisecond)
	h.Append("telegram:1", compute.Message{Role: "user", Content: "early"})
	time.Sleep(25 * time.Millisecond)
	if got := h.Load("telegram:1"); len(got) != 0 {
		t.Errorf("expired bucket should Load empty; got %d msgs", len(got))
	}
}

func TestChatHistorySeparatesByChat(t *testing.T) {
	t.Parallel()
	h := newChatHistory(20, time.Hour)
	h.Append("telegram:1", compute.Message{Role: "user", Content: "alice"})
	h.Append("telegram:2", compute.Message{Role: "user", Content: "bob"})
	a := h.Load("telegram:1")
	b := h.Load("telegram:2")
	if len(a) != 1 || a[0].Content != "alice" {
		t.Errorf("chat 1: %+v", a)
	}
	if len(b) != 1 || b[0].Content != "bob" {
		t.Errorf("chat 2: %+v", b)
	}
}

func TestNewTurnMessagesStripsSystemAndPrior(t *testing.T) {
	t.Parallel()
	all := []compute.Message{
		{Role: "system", Content: "system prompt"},
		{Role: "user", Content: "old user msg"},
		{Role: "assistant", Content: "old assistant reply"},
		{Role: "user", Content: "new user msg"},
		{Role: "assistant", ToolCalls: []compute.ToolCall{{Name: "fetch_url"}}},
		{Role: "tool", Content: "tool result"},
		{Role: "assistant", Content: "final reply"},
	}
	// turnStart is an absolute index into the list: system + 2 prior.
	got := newTurnMessages(all, 3)
	if len(got) != 4 {
		t.Fatalf("len=%d want 4 (user + asst-tool-call + tool result + final asst)", len(got))
	}
	if got[0].Role != "user" || got[0].Content != "new user msg" {
		t.Errorf("first new msg: %+v", got[0])
	}
	if len(got[1].ToolCalls) != 1 {
		t.Errorf("tool call should survive: %+v", got[1])
	}
	if got[2].Role != "tool" {
		t.Errorf("tool result should survive: %+v", got[2])
	}
	if got[3].Content != "final reply" {
		t.Errorf("final reply: %+v", got[3])
	}
}

func TestNewTurnMessagesNoSystemPrefix(t *testing.T) {
	t.Parallel()
	all := []compute.Message{
		{Role: "user", Content: "u"},
		{Role: "assistant", Content: "a"},
	}
	got := newTurnMessages(all, 0)
	if len(got) != 2 {
		t.Errorf("without system prefix all messages should appear: %+v", got)
	}
}

func TestNewTurnMessagesOverflowSafe(t *testing.T) {
	t.Parallel()
	all := []compute.Message{
		{Role: "system", Content: "s"},
		{Role: "user", Content: "u"},
	}
	// Defensive: an index past the end shouldn't crash — a lost turn
	// beats a crashed gateway.
	if got := newTurnMessages(all, 100); got != nil {
		t.Errorf("overflow should yield nil; got %+v", got)
	}
	if got := newTurnMessages(all, -1); got != nil {
		t.Errorf("negative index should yield nil; got %+v", got)
	}
}

func TestChatHistoryForget(t *testing.T) {
	t.Parallel()
	h := newChatHistory(20, time.Hour)
	h.Append("telegram:1", compute.Message{Role: "user", Content: "hello"})
	h.Forget("telegram:1")
	if got := h.Load("telegram:1"); len(got) != 0 {
		t.Errorf("Forget should clear; got %d", len(got))
	}
}

// fakeSessionStore is an in-process SessionStore for exercising the
// conversationLog tiering without a raft cluster.
type fakeSessionStore struct {
	mu        sync.Mutex
	msgs      map[string][]compute.Message
	summaries map[string]string
	appendErr error
	loadErr   error
	appends   int
}

func newFakeSessionStore() *fakeSessionStore {
	return &fakeSessionStore{msgs: map[string][]compute.Message{}, summaries: map[string]string{}}
}

func (f *fakeSessionStore) LoadTranscript(_ context.Context, ref SessionRef) (Transcript, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.loadErr != nil {
		return Transcript{}, f.loadErr
	}
	all := f.msgs[cacheKey(ref)]
	return Transcript{
		Summary:  f.summaries[cacheKey(ref)],
		Messages: append([]compute.Message(nil), all...),
	}, nil
}

func (f *fakeSessionStore) Append(_ context.Context, ref SessionRef, _ string, msgs []compute.Message) (SessionPosition, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.appends++
	if f.appendErr != nil {
		return SessionPosition{}, f.appendErr
	}
	k := cacheKey(ref)
	f.msgs[k] = append(f.msgs[k], msgs...)
	return SessionPosition{}, nil
}

func (f *fakeSessionStore) Forget(_ context.Context, ref SessionRef) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.msgs, cacheKey(ref))
	return nil
}

func testRef() SessionRef {
	return SessionRef{Channel: "telegram", ChannelID: "7", UserID: "alice"}
}

func TestConversationLogPersistsAndReloads(t *testing.T) {
	t.Parallel()
	store := newFakeSessionStore()
	ref := testRef()

	first := newConversationLog(store, nil, ConversationConfig{}, nil)
	first.Append(context.Background(), ref, "turn-1", []compute.Message{
		{Role: "user", Content: "remember this"},
		{Role: "assistant", Content: "noted"},
	})

	// A fresh log = a restarted process: empty cache, durable store
	// intact. This is the whole point of the feature.
	second := newConversationLog(store, nil, ConversationConfig{}, nil)
	got := second.Load(context.Background(), ref).Messages
	if len(got) != 2 {
		t.Fatalf("after restart Load = %d messages; want 2", len(got))
	}
	if got[0].Content != "remember this" {
		t.Errorf("lost content across restart: %+v", got)
	}
}

func TestConversationLogWithoutDurableStoreUsesCache(t *testing.T) {
	t.Parallel()
	c := newConversationLog(nil, nil, ConversationConfig{}, nil)
	ref := testRef()
	c.Append(context.Background(), ref, "t", []compute.Message{{Role: "user", Content: "hi"}})
	if got := c.Load(context.Background(), ref).Messages; len(got) != 1 {
		t.Errorf("Load = %d; want 1 from cache", len(got))
	}
}

// The follower case: durable writes fail, so the conversation has to
// stay coherent on the cache alone.
func TestConversationLogFallsBackWhenNotLeader(t *testing.T) {
	t.Parallel()
	store := newFakeSessionStore()
	store.appendErr = ErrSessionUnavailable
	c := newConversationLog(store, nil, ConversationConfig{}, nil)
	ref := testRef()

	c.Append(context.Background(), ref, "t", []compute.Message{{Role: "user", Content: "on a follower"}})
	got := c.Load(context.Background(), ref).Messages
	if len(got) != 1 || got[0].Content != "on a follower" {
		t.Errorf("Load = %+v; want the cached message despite the failed durable write", got)
	}
}

type laggingSessionStore struct {
	SessionStore
	transcript Transcript
	written    SessionPosition
	appendErr  error
	loadErr    error
}

func (s *laggingSessionStore) LoadTranscript(context.Context, SessionRef) (Transcript, error) {
	return s.transcript, s.loadErr
}

func (s *laggingSessionStore) Append(context.Context, SessionRef, string, []compute.Message) (SessionPosition, error) {
	return s.written, s.appendErr
}

func TestConversationLogKeepsAnsweredTurnDuringFollowerLag(t *testing.T) {
	for _, rejected := range []bool{false, true} {
		t.Run(fmt.Sprint("rejected=", rejected), func(t *testing.T) {
			ref, ctx := testRef(), t.Context()
			created := time.Now()
			store := &laggingSessionStore{transcript: Transcript{
				Position: SessionPosition{CreatedAt: created, NextSeq: 2},
				Messages: []compute.Message{{Seq: 1, TurnID: "paused", Role: "user", Content: "first leg"}},
			}}
			if rejected {
				store.appendErr = errors.New("forwarded claim rejected")
			} else {
				store.written = SessionPosition{CreatedAt: created, NextSeq: 3}
			}
			log := newConversationLog(store, nil, ConversationConfig{}, discardLogger())
			_ = log.Load(ctx, ref)
			answer := compute.Message{Role: "assistant", Content: "finished", UntrustedExposure: true}
			log.Append(ctx, ref, "paused", []compute.Message{answer})
			got := log.Load(ctx, ref)
			if len(got.Messages) != 2 || got.Messages[1].Content != answer.Content || !got.UntrustedExposure {
				t.Fatalf("lagging follower hid the answered leg: %+v", got)
			}
			if !rejected {
				// The replica has caught up and already folded the turn.
				store.transcript = Transcript{
					Position: store.written,
					Summary:  "both legs",
				}
				got = log.Load(ctx, ref)
				if got.Summary != "both legs" || len(got.Messages) != 0 {
					t.Fatalf("covered rows replayed from cache: %+v", got)
				}
			}
			// A reset observed on the replica retires the old generation's cache.
			store.transcript = Transcript{}
			if got := log.Load(ctx, ref); len(got.Messages) != 0 {
				t.Fatalf("old conversation resurfaced after reset: %+v", got)
			}
		})
	}
}

func TestConversationLogReconcilesFirstForwardedAppend(t *testing.T) {
	for _, reset := range []bool{false, true} {
		t.Run(fmt.Sprint("reset=", reset), func(t *testing.T) {
			ref, ctx := testRef(), t.Context()
			store := &laggingSessionStore{written: SessionPosition{CreatedAt: time.Now(), NextSeq: 3}}
			log := newConversationLog(store, nil, ConversationConfig{}, discardLogger())
			_ = log.Load(ctx, ref)
			log.Append(ctx, ref, "first", []compute.Message{
				{Role: "user", Content: "first question"},
				{Role: "assistant", Content: "first answer", UntrustedExposure: true},
			})
			if got := log.Load(ctx, ref); len(got.Messages) != 2 || got.Messages[1].Content != "first answer" || !got.UntrustedExposure {
				t.Fatalf("empty replica hid the forwarded turn: %+v", got)
			}

			// The first nonempty read either observes the write or skips straight
			// to a session recreated on another node.
			store.transcript = Transcript{
				Position: store.written,
				Messages: []compute.Message{
					{Seq: 1, TurnID: "first", Role: "user", Content: "first question"},
					{Seq: 2, TurnID: "first", Role: "assistant", Content: "first answer", UntrustedExposure: true},
				},
				UntrustedExposure: true,
			}
			if reset {
				store.transcript.Position.CreatedAt = store.written.CreatedAt.Add(time.Second)
				store.transcript.Messages = []compute.Message{
					{Seq: 1, TurnID: "replacement", Role: "user", Content: "new question"},
					{Seq: 2, TurnID: "replacement", Role: "assistant", Content: "new answer"},
				}
				store.transcript.UntrustedExposure = false
			}
			for range 2 {
				got := log.Load(ctx, ref)
				if !reflect.DeepEqual(got.Messages, store.transcript.Messages) || got.UntrustedExposure != store.transcript.UntrustedExposure {
					t.Fatalf("want only the durable turn from the observed generation, got %+v", got)
				}
			}
			if reset && len(log.cache.Load(cacheKey(ref))) != 0 {
				t.Fatal("forgotten turn still available for cache fallback")
			}
		})
	}
}

func TestConversationLogFallsBackWhenDurableReadFails(t *testing.T) {
	t.Parallel()
	store := newFakeSessionStore()
	c := newConversationLog(store, nil, ConversationConfig{}, nil)
	ref := testRef()
	c.Append(context.Background(), ref, "t", []compute.Message{{Role: "user", Content: "cached"}})

	store.mu.Lock()
	store.loadErr = errors.New("bbolt exploded")
	store.mu.Unlock()

	got := c.Load(context.Background(), ref).Messages
	if len(got) != 1 || got[0].Content != "cached" {
		t.Errorf("Load = %+v; want cache fallback on durable read error", got)
	}
}

func TestConversationLogForgetClearsBothTiers(t *testing.T) {
	t.Parallel()
	store := newFakeSessionStore()
	c := newConversationLog(store, nil, ConversationConfig{}, nil)
	ref := testRef()
	c.Append(context.Background(), ref, "t", []compute.Message{{Role: "user", Content: "x"}})

	if err := c.Forget(context.Background(), ref); err != nil {
		t.Fatalf("Forget: %v", err)
	}
	if got := c.Load(context.Background(), ref).Messages; len(got) != 0 {
		t.Errorf("Load after Forget = %d; want 0", len(got))
	}
	if got, _ := store.LoadTranscript(context.Background(), ref); len(got.Messages) != 0 {
		t.Errorf("durable store still holds %d messages after Forget", len(got.Messages))
	}
}

func TestConversationLogSkipsEmptyAppend(t *testing.T) {
	t.Parallel()
	store := newFakeSessionStore()
	c := newConversationLog(store, nil, ConversationConfig{}, nil)
	c.Append(context.Background(), testRef(), "t", nil)
	if store.appends != 0 {
		t.Errorf("empty append reached the durable store %d times", store.appends)
	}
}

func TestConversationLogLoadsAllUncoveredRows(t *testing.T) {
	t.Parallel()
	store := newFakeSessionStore()
	ref := testRef()
	c := newConversationLog(store, nil, ConversationConfig{}, nil)
	for i := range 10 {
		c.Append(context.Background(), ref, "t", []compute.Message{
			{Role: "user", Content: fmt.Sprintf("m%d", i)},
		})
	}
	if got := c.Load(context.Background(), ref).Messages; len(got) != 10 {
		t.Errorf("loaded %d messages, want all 10 uncovered rows", len(got))
	}
}

func TestConversationCacheHonoursConfiguredSize(t *testing.T) {
	t.Parallel()
	// No durable store, so everything rides on the cache.
	c := newConversationLog(nil, nil, ConversationConfig{CacheMessages: 2, CacheTTL: time.Hour}, nil)
	ref := testRef()
	for i := range 8 {
		c.Append(context.Background(), ref, "t", []compute.Message{
			{Role: "user", Content: fmt.Sprintf("m%d", i)},
		})
	}
	if got := c.Load(context.Background(), ref).Messages; len(got) != 2 {
		t.Errorf("cache held %d messages, want the configured 2", len(got))
	}
}

func (f *fakeSessionStore) Supersede(_ context.Context, ref SessionRef, turnID string, msgs []compute.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.appendErr != nil {
		return f.appendErr
	}
	key := cacheKey(ref)
	f.msgs[key] = append(withoutTurn(f.msgs[key], turnID), msgs...)
	return nil
}

// recordingStore records the work restrictions each durable write actually
// carried, so a test can prove what crossed into persistent storage.
type recordingStore struct {
	*fakeSessionStore
	recMu        sync.Mutex
	restrictions []*pb.WorkRestrictions
}

func (r *recordingStore) record(ctx context.Context) {
	r.recMu.Lock()
	defer r.recMu.Unlock()
	r.restrictions = append(r.restrictions, turn.RestrictionsFrom(ctx))
}

func (r *recordingStore) Append(ctx context.Context, ref SessionRef, turnID string, msgs []compute.Message) (SessionPosition, error) {
	r.record(ctx)
	return r.fakeSessionStore.Append(ctx, ref, turnID, msgs)
}

func (r *recordingStore) Supersede(ctx context.Context, ref SessionRef, turnID string, msgs []compute.Message) error {
	r.record(ctx)
	return r.fakeSessionStore.Supersede(ctx, ref, turnID, msgs)
}

func (r *recordingStore) lastRestrictions() *pb.WorkRestrictions {
	r.recMu.Lock()
	defer r.recMu.Unlock()
	if len(r.restrictions) == 0 {
		return nil
	}
	return r.restrictions[len(r.restrictions)-1]
}

// TestConversationWritesCarryResponseRestrictions proves the restrictions a
// turn finished under reach the durable store. The gateway context carries no
// restrictions of its own; the runner's response does, and the write context
// must carry them so the session record keeps the local-only marker. Ordinary,
// confirmation-resume and supersede writes all take the same path.
func TestConversationWritesCarryResponseRestrictions(t *testing.T) {
	t.Parallel()
	msgs := []compute.Message{{Role: "user", Content: "hi"}, {Role: "assistant", Content: "hello"}}
	resp := &turn.Response{WorkRestrictions: &pb.WorkRestrictions{LocalOnly: true}}
	cases := []struct {
		name        string
		base        context.Context
		resp        *turn.Response
		write       func(log *conversationLog, ctx context.Context)
		wantLocal   bool
		wantFlagged bool
	}{
		{name: "ordinary append carries response restrictions", base: context.Background(), resp: resp, write: func(log *conversationLog, ctx context.Context) { log.Append(ctx, testRef(), "turn-1", msgs) }, wantLocal: true},
		{name: "confirmation append keeps inherited restrictions", base: turn.WithRestrictions(context.Background(), &pb.WorkRestrictions{Flagged: true}), resp: resp, write: func(log *conversationLog, ctx context.Context) { log.Append(ctx, testRef(), "turn-1", msgs) }, wantLocal: true, wantFlagged: true},
		{name: "supersede carries response restrictions", base: context.Background(), resp: resp, write: func(log *conversationLog, ctx context.Context) { log.Supersede(ctx, testRef(), "turn-1", msgs) }, wantLocal: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &recordingStore{fakeSessionStore: newFakeSessionStore()}
			log := newConversationLog(store, nil, ConversationConfig{}, nil)
			tc.write(log, responseContext(tc.base, tc.resp))
			got := store.lastRestrictions()
			if got == nil {
				t.Fatalf("%s: durable write saw no restrictions", tc.name)
			}
			if got.GetLocalOnly() != tc.wantLocal {
				t.Errorf("%s: local-only = %v, want %v", tc.name, got.GetLocalOnly(), tc.wantLocal)
			}
			if got.GetFlagged() != tc.wantFlagged {
				t.Errorf("%s: flagged = %v, want %v", tc.name, got.GetFlagged(), tc.wantFlagged)
			}
		})
	}
}
