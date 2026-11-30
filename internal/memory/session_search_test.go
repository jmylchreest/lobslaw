package memory

import (
	"bytes"
	"log/slog"
	"math"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/identity"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// ageSession backdates a session's last activity, which Append always sets to now.
func ageSession(t *testing.T, s *SessionService, ref SessionRef, age time.Duration) {
	t.Helper()
	id, err := sessionID(ref.Channel, ref.ChannelID)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := s.loadRecord(id)
	if err != nil || rec == nil {
		t.Fatalf("load %s: %v", id, err)
	}
	rec.UpdatedAt = timestamppb.New(time.Now().Add(-age))
	raw, err := proto.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.Put(BucketSessions, id, raw); err != nil {
		t.Fatal(err)
	}
}

// requestSizedBytes bounds what a search may allocate for a tiny corpus, whatever limit the request carries.
const requestSizedBytes = 1 << 20

// allocatedBy reports the bytes fn allocates. Not parallel-safe, so its callers do not call t.Parallel.
func allocatedBy(fn func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// Request limits come from gRPC and the CLI unbounded, so they must cap results, never size allocations up front.
func TestHugeRequestLimitsDoNotSizeAllocations(t *testing.T) {
	s := testSessionService(t, 0)
	seedSession(t, s, SessionRef{Channel: "rest", ChannelID: "a"}, "the boiler pressure", "boiler again")
	storeEpisodic(t, s.store, &lobslawv1.EpisodicRecord{Id: "e1", Event: "sourdough starter", Owner: "user:alice"})

	var hits []SessionSearchHit
	var err error
	if n := allocatedBy(func() {
		hits, err = s.SearchTranscripts(t.Context(), SessionSearchQuery{Text: "boiler", SnippetsPerSession: 1 << 20, Limit: math.MaxInt})
	}); err != nil || len(hits) != 1 || len(hits[0].Snippets) != 2 || n > requestSizedBytes {
		t.Errorf("transcripts: %d hits, err %v, allocated %d bytes; want 1 hit with 2 snippets under %d", len(hits), err, n, requestSizedBytes)
	}

	var lexical []LexicalHit
	if n := allocatedBy(func() {
		lexical, err = LexicalSearch(t.Context(), s.store, []string{"sourdough"}, math.MaxInt, For(identity.User("alice")), "")
	}); err != nil || len(lexical) != 1 || n > requestSizedBytes {
		t.Errorf("lexical: %d hits, err %v, allocated %d bytes; want 1 under %d", len(lexical), err, n, requestSizedBytes)
	}
}

func hitIDs(hits []SessionSearchHit) []string {
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.Session.ChannelId
	}
	return out
}

// The transcript scan reads SessionMessage bytes by field number; a renumbered field would decode the wrong data silently.
func TestMessageScanEntryMatchesSessionMessageWireFormat(t *testing.T) {
	t.Parallel()
	msg := &lobslawv1.SessionMessage{
		SessionId: "rest:a", Seq: 42, Role: "assistant", Content: "the content", TurnId: "task-daily-1",
		ToolCalls: []*lobslawv1.SessionToolCall{{Id: "c1", Name: "shell"}}, ToolCallId: "c0", Timestamp: timestamppb.Now(),
	}
	raw, err := proto.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	var m messageScanEntry
	if err := m.decode(raw); err != nil {
		t.Fatal(err)
	}
	if m.seq != msg.Seq || string(m.role) != msg.Role || string(m.content) != msg.Content || string(m.turnID) != msg.TurnId {
		t.Errorf("decoded seq=%d role=%q content=%q turn=%q", m.seq, m.role, m.content, m.turnID)
	}
	if !m.scheduled() {
		t.Error("a task- turn was not recognised as scheduler-originated")
	}
}

// Transcript search tokenises exactly as memory_search does, CJK bigrams and word starts included.
func TestSearchTranscriptsTokenisesLikeMemorySearch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, content, query string
		want                 bool
	}{
		{"spaced query finds the hyphenated form", "ran docker-compose up -d", "docker compose up", true},
		{"CJK query matches through bigrams", "我住在東京", "東京在哪", true},
		{"kana query", "わたしはとうきょうにすむ", "とうきょう", true},
		{"error code after punctuation", "Error: ERR_2291 again", "err_2291", true},
		{"a query with no surviving term is matched whole", "run ls -la here", "ls", true},
		{"no match inside a word", "they had already left", "hey", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := testSessionService(t, 0)
			seedSession(t, s, SessionRef{Channel: "rest", ChannelID: "a"}, tc.content)
			hits, err := s.SearchTranscripts(t.Context(), SessionSearchQuery{Text: tc.query})
			if err != nil {
				t.Fatal(err)
			}
			if got := len(hits) == 1; got != tc.want {
				t.Errorf("query %q against %q matched = %v, want %v", tc.query, tc.content, got, tc.want)
			}
		})
	}
}

// Score × recency, where recency floors at half: a two-year-old full match (≈0.50) loses to a fresh
// two-of-three match (0.67), beats fresh one-of-three matches (0.33), and more matches only tilt the order.
func TestSearchTranscriptsOrdersByRelevanceWithRecencyAsMultiplier(t *testing.T) {
	t.Parallel()
	s := testSessionService(t, 0)
	oldFull := SessionRef{Channel: "rest", ChannelID: "old-full"}
	freshFull := SessionRef{Channel: "rest", ChannelID: "fresh-full"}
	freshTwo := SessionRef{Channel: "rest", ChannelID: "fresh-two-thirds"}
	busyPartial := SessionRef{Channel: "rest", ChannelID: "busy-partial"}
	partial := SessionRef{Channel: "rest", ChannelID: "partial"}
	seedSession(t, s, oldFull, "the boiler pressure valve was replaced")
	seedSession(t, s, freshFull, "boiler pressure valve looks fine")
	seedSession(t, s, freshTwo, "boiler pressure dropped again")
	seedSession(t, s, busyPartial, "boiler again", "boiler is noisy", "topped up the boiler")
	seedSession(t, s, partial, "boiler service booked")
	ageSession(t, s, oldFull, 2*365*24*time.Hour)

	hits, err := s.SearchTranscripts(t.Context(), SessionSearchQuery{Text: "boiler pressure valve"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := hitIDs(hits), []string{"fresh-full", "fresh-two-thirds", "old-full", "busy-partial", "partial"}; !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

// Snippets are the best-covered messages, not the first ones, so an early throwaway mention loses to the substantive one.
func TestSearchTranscriptsReturnsBestSnippetsNotFirst(t *testing.T) {
	t.Parallel()
	s := testSessionService(t, 0)
	seedSession(t, s, SessionRef{Channel: "rest", ChannelID: "a"},
		"docker came up briefly", "unrelated chatter", "docker compose failed on the volume mount", "docker again")
	for _, tc := range []struct {
		per  int
		want []string
	}{
		{1, []string{"docker compose failed on the volume mount"}},
		{2, []string{"docker compose failed on the volume mount", "docker again"}},
	} {
		hits, err := s.SearchTranscripts(t.Context(), SessionSearchQuery{Text: "docker compose", SnippetsPerSession: tc.per})
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 1 || hits[0].Matches != 3 {
			t.Fatalf("got %+v, want one session with 3 matching messages", hits)
		}
		got := make([]string, len(hits[0].Snippets))
		for i, sn := range hits[0].Snippets {
			got[i] = sn.Text
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%d snippets = %q, want %q", tc.per, got, tc.want)
		}
	}
}

// Scheduler turns count for less, never for nothing: they rank below conversation and remain findable on their own.
func TestSearchTranscriptsDemotesScheduledTurns(t *testing.T) {
	t.Parallel()
	appendTurn := func(t *testing.T, s *SessionService, ref SessionRef, turnID string, texts ...string) {
		t.Helper()
		for _, txt := range texts {
			if _, err := s.Append(t.Context(), ref, turnID, []TranscriptMessage{userMsg(txt)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	cron := SessionRef{Channel: "rest", ChannelID: "cron"}
	chat := SessionRef{Channel: "rest", ChannelID: "chat"}

	t.Run("five cron mentions stay below one person's", func(t *testing.T) {
		t.Parallel()
		s := testSessionService(t, 0)
		appendTurn(t, s, chat, "tg-1", "is the nightly backup still running?")
		appendTurn(t, s, cron, ScheduledTaskTurnPrefix+"backup-1", slices.Repeat([]string{"backup completed: 3 GB"}, 4)...)
		appendTurn(t, s, cron, CommitmentTurnPrefix+"backup-2", "backup completed: 3 GB")
		hits, err := s.SearchTranscripts(t.Context(), SessionSearchQuery{Text: "backup"})
		if err != nil {
			t.Fatal(err)
		}
		if got, want := hitIDs(hits), []string{"chat", "cron"}; !slices.Equal(got, want) {
			t.Errorf("order = %v, want %v", got, want)
		}
	})
	t.Run("no volume of cron output outranks a full human match at any age", func(t *testing.T) {
		t.Parallel()
		cronAtAnyVolume := sessionRelevance(scheduledTurnWeight, 1e6*scheduledTurnWeight)
		if humanFullyDecayed := float32(recencyFloor); cronAtAnyVolume >= humanFullyDecayed {
			t.Errorf("cron relevance %v reaches a fully decayed full match %v", cronAtAnyVolume, humanFullyDecayed)
		}
	})
	t.Run("still reachable when it is the only match", func(t *testing.T) {
		t.Parallel()
		s := testSessionService(t, 0)
		appendTurn(t, s, chat, "tg-1", "what's for dinner")
		appendTurn(t, s, cron, ScheduledTaskTurnPrefix+"backup-1", "backup completed: 3 GB")
		hits, err := s.SearchTranscripts(t.Context(), SessionSearchQuery{Text: "backup"})
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 1 || hits[0].Session.ChannelId != "cron" || !strings.Contains(hits[0].Snippets[0].Text, "backup") {
			t.Errorf("got %+v, want the scheduler session", hits)
		}
	})
}

func TestSearchTranscriptsSnippetUsesOriginalByteOffsets(t *testing.T) {
	for _, pad := range []string{"İ", "Ⱥ"} {
		t.Run(pad, func(t *testing.T) {
			s := testSessionService(t, 0)
			content := strings.Repeat(pad, snippetContextBytes) + " TARGET " + strings.Repeat("z", snippetContextBytes)
			seedSession(t, s, SessionRef{Channel: "rest", ChannelID: "unicode"}, content)
			hits, err := s.SearchTranscripts(t.Context(), SessionSearchQuery{Text: "target"})
			if err != nil || len(hits) != 1 || len(hits[0].Snippets) != 1 {
				t.Fatalf("search: %+v, %v", hits, err)
			}
			if text := hits[0].Snippets[0].Text; !utf8.ValidString(text) || !strings.Contains(text, "TARGET") {
				t.Errorf("snippet lost match or UTF-8: %q", text)
			}
		})
	}
}

func TestSearchTranscriptsSkipsCorruptMessage(t *testing.T) {
	s := testSessionService(t, 0)
	ref := SessionRef{Channel: "rest", ChannelID: "damaged"}
	seedSession(t, s, ref, "boiler before", "boiler corrupt", "boiler after")
	seedSession(t, s, SessionRef{Channel: "rest", ChannelID: "intact"}, "boiler elsewhere")
	id, err := sessionID(ref.Channel, ref.ChannelID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.Put(BucketSessionMessages, sessionMessageKey(id, 2), []byte{0xff}); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)
	hits, err := s.SearchTranscripts(t.Context(), SessionSearchQuery{Text: "boiler"})
	if err != nil || len(hits) != 2 {
		t.Fatalf("search: %+v, %v", hits, err)
	}
	for _, hit := range hits {
		if hit.Session.Id == id && (hit.Matches != 2 || len(hit.Snippets) != 2) {
			t.Errorf("valid messages in damaged session lost: %+v", hit)
		}
	}
	if !strings.Contains(logs.String(), "skipped=1") {
		t.Errorf("skip count not logged: %s", &logs)
	}
}
