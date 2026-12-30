package memory

import (
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/identity"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// A record the field scan accepts but the full decode rejects must not cost the caller a result.
func TestLexicalSearchFillsLimitPastUndecodableRecords(t *testing.T) {
	t.Parallel()
	s, _ := newTestStore(t)
	// Invalid UTF-8 in a proto3 string: the scan reads bytes, proto.Unmarshal refuses it.
	var bad []byte
	bad = protowire.AppendTag(bad, episodicFieldEvent, protowire.BytesType)
	bad = protowire.AppendString(bad, "sourdough starter \xff")
	bad = protowire.AppendTag(bad, episodicFieldOwner, protowire.BytesType)
	bad = protowire.AppendString(bad, "user:alice")
	if err := s.Put(BucketEpisodicRecords, "a-bad", bad); err != nil {
		t.Fatal(err)
	}
	storeEpisodic(t, s, &lobslawv1.EpisodicRecord{Id: "b-good", Event: "sourdough loaf", Owner: "user:alice"})

	hits, err := LexicalSearch(t.Context(), s, []string{"sourdough", "starter"}, 1, For(identity.User("alice")), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Record.Id != "b-good" {
		t.Errorf("got %d hits, want the one decodable record", len(hits))
	}
}

// Records the caller cannot read must not take the ranked slots, however well they match.
func TestLexicalSearchRanksOnlyReadableRecords(t *testing.T) {
	t.Parallel()
	s, _ := newTestStore(t)
	for _, id := range []string{"bob-1", "bob-2", "bob-3"} {
		storeEpisodic(t, s, &lobslawv1.EpisodicRecord{Id: id, Event: "sourdough starter", Owner: "user:bob"})
	}
	storeEpisodic(t, s, &lobslawv1.EpisodicRecord{Id: "alice-1", Event: "sourdough loaf", Owner: "user:alice"})

	hits, err := LexicalSearch(t.Context(), s, []string{"sourdough", "starter"}, 1, For(identity.User("alice")), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Record.Id != "alice-1" {
		t.Errorf("got %d hits, want alice's own record", len(hits))
	}
}

// storeEpisodic writes a record straight into the store, as search sees it after apply.
func storeEpisodic(t testing.TB, s *Store, rec *lobslawv1.EpisodicRecord) {
	t.Helper()
	raw, err := proto.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(BucketEpisodicRecords, rec.Id, raw); err != nil {
		t.Fatal(err)
	}
}

// The lexical scan reads EpisodicRecord bytes by field number; a renumbered field would decode the wrong data silently.
func TestEpisodicScanEntryMatchesEpisodicRecordWireFormat(t *testing.T) {
	t.Parallel()
	ts := timestamppb.New(time.Date(2026, 11, 30, 12, 0, 0, 123, time.UTC))
	rec := &lobslawv1.EpisodicRecord{
		Id: "e1", Event: "the event", Context: "the context", Importance: 7, Timestamp: ts,
		Tags: []string{"a", "work"}, Retention: lobslawv1.Retention_RETENTION_LONG_TERM,
		SourceIds: []string{"s1"}, Owner: "user:alice", Visibility: lobslawv1.Visibility_VISIBILITY_SHARED,
		SessionRef: "telegram:1:2", Via: []string{"web_search"},
	}
	raw, err := proto.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	var e episodicScanEntry
	if err := e.decode(raw, "work"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, got, want string }{
		{"event", string(e.event), rec.Event},
		{"context", string(e.context), rec.Context},
		{"owner", string(e.owner), rec.Owner},
		{"session_ref", string(e.sessionRef), rec.SessionRef},
	} {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", c.name, c.got, c.want)
		}
	}
	if e.retention != rec.Retention {
		t.Errorf("retention = %v, want %v", e.retention, rec.Retention)
	}
	if e.importance != rec.Importance || e.visibility != rec.Visibility || !e.tagged {
		t.Errorf("importance=%d visibility=%v tagged=%v; want %d %v true", e.importance, e.visibility, e.tagged, rec.Importance, rec.Visibility)
	}
	if e.tsNano != ts.AsTime().UnixNano() {
		t.Errorf("timestamp = %d, want %d", e.tsNano, ts.AsTime().UnixNano())
	}
	if err := e.decode(raw, "absent"); err != nil || e.tagged {
		t.Errorf("tagged = %v for a tag the record lacks (err %v)", e.tagged, err)
	}
}

func TestAppendLowerMatchesStringsToLower(t *testing.T) {
	t.Parallel()
	for _, in := range []string{"", "MiXeD Case 123", "ÉCOLE Straße ΣΊΣΥΦΟΣ", "東京 TOKYO", "bad\xffutf8 ÀB"} {
		if got, want := string(appendLower(nil, []byte(in))), strings.ToLower(in); got != want {
			t.Errorf("appendLower(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLexicalSearch(t *testing.T) {
	t.Parallel()
	alice := For(identity.User("alice"))
	old := timestamppb.New(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	recent := timestamppb.New(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	mine := func(id, event, context string, importance int32, ts *timestamppb.Timestamp, tags ...string) *lobslawv1.EpisodicRecord {
		return &lobslawv1.EpisodicRecord{Id: id, Event: event, Context: context, Importance: importance, Timestamp: ts,
			Tags: tags, Owner: "user:alice", Visibility: lobslawv1.Visibility_VISIBILITY_PRIVATE}
	}
	s, _ := newTestStore(t)
	for _, rec := range []*lobslawv1.EpisodicRecord{
		mine("both", "sourdough starter", "fed on tuesdays", 3, old),
		mine("one-hi", "sourdough loaf", "", 9, old, "baking"),
		mine("one-new", "starter motor", "", 5, recent),
		mine("one-old", "starter pistol", "", 5, old),
		mine("tie-b", "starter kit", "", 1, old),
		mine("tie-a", "starter set", "", 1, old),
		mine("split", "sour", "dough", 5, recent),
		mine("inside", "restarter", "", 5, recent),
		{Id: "bob", Event: "sourdough starter", Owner: "user:bob", Visibility: lobslawv1.Visibility_VISIBILITY_PRIVATE},
	} {
		storeEpisodic(t, s, rec)
	}
	for _, tc := range []struct {
		name  string
		terms []string
		limit int
		tag   string
		want  []string
	}{
		{"matches then importance then newer then id", []string{"sourdough", "starter"}, 10, "", []string{"both", "one-hi", "one-new", "one-old", "tie-a", "tie-b"}},
		{"limit keeps the best", []string{"sourdough", "starter"}, 2, "", []string{"both", "one-hi"}},
		{"tag filter", []string{"sourdough"}, 10, "baking", []string{"one-hi"}},
		{"event and context never fuse into one word", []string{"sourdough"}, 10, "", []string{"one-hi", "both"}},
		{"no terms", nil, 10, "", []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			hits, err := LexicalSearch(t.Context(), s, tc.terms, tc.limit, alice, tc.tag)
			if err != nil {
				t.Fatal(err)
			}
			got := make([]string, len(hits))
			for i, h := range hits {
				got[i] = h.Record.Id
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMatchesAtWordStart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		hay, tok string
		want     bool
	}{
		// The actual incident: the greeting's only surviving term
		// against ordinary prose.
		{"they had already been bought", "hey", false},
		{"expenses are refused unless they are filed", "hey", false},
		{"我住在東京", "東京", true},
		{"わたしはとうきょうにすむ", "とうきょう", true},
		{"わたしはトウキョウにすむ", "トウキョウ", true},
		{"저는서울에살아요", "서울", true},
		{"ฉันไปกรุงเทพ", "กรุงเทพ", true},
		{"visit東京", "東京", true},
		{"東京running", "run", true},
		{"東京they", "hey", false},
		{"item752", "752", false},

		{"hey there, what's the plan", "hey", true},
		{"the sourdough starter is fed on tuesdays", "sourdough", true},

		// Prefixes still match, deliberately: there is no stemmer
		// here, and losing "run" -> "running" to fix "hey" -> "they"
		// would trade one class of miss for another.
		{"john has been running three times a week", "run", true},
		{"the boiler service contract renews", "renew", true},

		// A suffix or interior match is exactly what was wrong.
		{"the boiler service contract renews", "news", false},
		{"tinned new potatoes", "potato", true},
		{"tinned new potatoes", "otato", false},

		{"cattery needs booking", "cat", true},
		{"the concatenation is wrong", "cat", false},

		// Word starts after punctuation and digits, not only spaces.
		{"bought oat-bars yesterday", "bars", true},
		{"item 752 was ticked off", "752", true},

		// A multi-byte letter before the match is still a letter, so
		// this must not be read as a boundary.
		{"caféhey is not a word", "hey", false},

		{"", "hey", false},
		{"short", "muchlongertoken", false},
	} {
		if got := IndexAtWordStart([]byte(tc.hay), []byte(tc.tok)) >= 0; got != tc.want {
			t.Errorf("IndexAtWordStart(%q, %q) matched = %v, want %v", tc.hay, tc.tok, got, tc.want)
		}
	}
}

func TestTokeniseQuerySpaceFreeRuns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		query string
		want  []string
	}{
		{query: "我住在東京", want: []string{"我住", "住在", "在東", "東京"}},
		{query: "とうきょう", want: []string{"とう", "うき", "きょ", "ょう"}},
		{query: "トウキョウ", want: []string{"トウ", "ウキ", "キョ", "ョウ"}},
		{query: "서울에서", want: []string{"서울", "울에", "에서"}},
		{query: "ภาษาไทย", want: []string{"ภา", "าษ", "ษา", "าไ", "ไท", "ทย"}},
		{query: "東", want: []string{"東"}},
		{query: "東京", want: []string{"東京"}},
		{query: "𠮷野家", want: []string{"𠮷野", "野家"}},
		{query: "THE東京Runner's", want: []string{"東京", "runner"}},
		{query: "東京、大阪。", want: []string{"東京", "大阪"}},
		{query: "東京 大阪", want: []string{"東京", "大阪"}},
		{query: "hey they running", want: []string{"hey", "running"}},
	} {
		t.Run(tc.query, func(t *testing.T) {
			if got := TokeniseQuery(tc.query); !slices.Equal(got, tc.want) {
				t.Errorf("TokeniseQuery(%q) = %v, want %v", tc.query, got, tc.want)
			}
		})
	}
}

func TestTokeniseQueryReducesContractions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		query string
		want  []string
	}{
		// "what" is a stopword; "what's" was not, so the identical
		// question kept a term depending on how it was typed.
		{"what's new?", []string{"new"}},
		{"what is new?", []string{"new"}},
		// A possessive reduces to the word worth searching for.
		{"john's shopping list", []string{"john", "shopping", "list"}},
		// n't likewise, and "does" is not in the list so it survives.
		{"doesn't matter", []string{"does", "matter"}},
		// Not a contraction; must not be mangled.
		{"the boss stopped", []string{"boss", "stopped"}},
	} {
		got := TokeniseQuery(tc.query)
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("TokeniseQuery(%q) = %v, want %v", tc.query, got, tc.want)
		}
	}
}
