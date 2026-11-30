package compute

import (
	"context"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/memory"
)

// WHY THE LEXICAL PATH SCORED GREETINGS PERFECTLY.
//
// Two defects, and neither was reachable by tuning the floor:
//
//   - Matching was strings.Contains, which matches inside a longer
//     word. "hey" matched "they", so "Hey you there?" scored 1.0
//     against any record containing an ordinary English "they".
//   - The score is matched terms over total terms, so a query that
//     survives tokenisation as ONE term is quantised to {0, 1}. A
//     single word appearing somewhere produced the maximum score,
//     indistinguishable from a fully matched query.
//
// The first is fixed for every caller, because it is a bug. The second
// is a rule applied to passive recall only, because searching for one
// word explicitly is a reasonable thing to ask for.

func TestPassiveLexicalRecallSpaceFreeScripts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, event, query string
	}{
		{name: "Han", event: "我住在東京", query: "東京在哪"},
		{name: "Hiragana", event: "わたしはとうきょうにすむ", query: "とうきょう"},
		{name: "Katakana", event: "わたしはトウキョウにすむ", query: "トウキョウ"},
		{name: "Hangul", event: "저는서울에서살아요", query: "서울에서"},
		{name: "Thai", event: "ฉันพูดภาษาไทย", query: "ภาษาไทย"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newMemoryStoreForTest(t)
			seedEpisodicOnly(t, store, "e1", tc.event, nil)
			e := NewContextEngine(ContextEngineConfig{Store: store})
			got := e.Assemble(operatorTurn(t.Context()), tc.query).Rendered()
			if !strings.Contains(got, tc.event) {
				t.Errorf("query %q did not recall %q: %s", tc.query, tc.event, got)
			}
		})
	}
}

// A greeting reaches the scorer as one term and would score 1.0. The
// rule is checked before the scan, so it costs no bucket walk either.
func TestPassiveLexicalRecallDeclinesSingleTermQueries(t *testing.T) {
	t.Parallel()
	store := newMemoryStoreForTest(t)
	// Contains "they", which the old substring match found "hey" in.
	seedEpisodicOnly(t, store, "e1",
		"added galaxy chocolate to the list because they asked for it", nil)

	e := NewContextEngine(ContextEngineConfig{Store: store})
	for _, greeting := range []string{"Hey you there?", "morning", "still there?", "you around?"} {
		if got := e.Assemble(operatorTurn(context.Background()), greeting).Rendered(); got != "" {
			t.Errorf("the greeting %q recalled something:\n%s", greeting, got)
		}
	}

	// The same corpus is still reachable by a real question, so the
	// rule is declining short queries rather than breaking recall.
	got := e.Assemble(operatorTurn(context.Background()), "was the galaxy chocolate added").Rendered()
	if !strings.Contains(got, "chocolate") {
		t.Errorf("a real question recalled nothing:\n%s", got)
	}
}

// THE PART THAT MUST NOT REGRESS.
//
// The minimum-term rule is a policy about UNINVITED recall. memory_search
// is an explicit request, and asking it for a single word is entirely
// reasonable — so it runs the same scan without the rule. If this ever
// starts failing, the rule has leaked out of the passive path and the
// agent has lost the ability to look something up by name.
func TestExplicitSearchStillAcceptsASingleTerm(t *testing.T) {
	t.Parallel()
	store := newMemoryStoreForTest(t)
	seedEpisodicOnly(t, store, "e1", "the sourdough starter is fed on tuesdays", nil)

	payload, _, err := RunMemorySearch(t.Context(), store, nil, memory.Everyone(), "sourdough", "", 5)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(payload), "sourdough") {
		t.Errorf("a one-word explicit search found nothing:\n%s", payload)
	}
}

func TestExplicitSearchAcceptsASingleCJKTerm(t *testing.T) {
	t.Parallel()
	store := newMemoryStoreForTest(t)
	seedEpisodicOnly(t, store, "e1", "我住在東京", nil)

	payload, _, err := RunMemorySearch(t.Context(), store, nil, memory.Everyone(), "東京", "", 5)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(payload), "我住在東京") {
		t.Errorf("a single CJK term found nothing: %s", payload)
	}
}

// The word-boundary fix applies to the explicit path too, because it
// is a bug rather than a policy: "hey" was never a match for "they" in
// either direction.
func TestExplicitSearchDoesNotMatchInsideWords(t *testing.T) {
	t.Parallel()
	store := newMemoryStoreForTest(t)
	seedEpisodicOnly(t, store, "e1", "they had already been bought", nil)

	payload, _, err := RunMemorySearch(t.Context(), store, nil, memory.Everyone(), "hey bought", "", 5)
	if err != nil {
		t.Fatal(err)
	}
	// "bought" is a real match, so the record is returned — what
	// matters is that it is not returned on the strength of "hey".
	if !strings.Contains(string(payload), "bought") {
		t.Fatalf("the record should still match on 'bought':\n%s", payload)
	}
	if memory.IndexAtWordStart([]byte("they had already been bought"), []byte("hey")) >= 0 {
		t.Error("'hey' still matches inside 'they'")
	}
}
