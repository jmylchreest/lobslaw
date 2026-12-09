package hearth

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"
)

func searchService(t testing.TB, owners map[string]*workspace) *Service {
	t.Helper()
	s, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	maps.Copy(s.state, owners)
	s.mu.Unlock()
	return s
}

func getSearch(t *testing.T, s *Service, owner, q string) (int, SearchResponse, string) {
	t.Helper()
	w := httptest.NewRecorder()
	s.Serve(w, httptest.NewRequest(http.MethodGet, "/v1/hearth/search?"+url.Values{"q": {q}}.Encode(), nil), owner)
	var res SearchResponse
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
	}
	return w.Code, res, w.Body.String()
}

func resultIDs(res SearchResponse) []string {
	ids := make([]string, 0, len(res.Results))
	for _, r := range res.Results {
		ids = append(ids, string(r.Type)+":"+r.ID)
	}
	return ids
}

func TestSearchOnlySeesTheCallersOwnRecords(t *testing.T) {
	mine, theirs := newWorkspace(), newWorkspace()
	mine.Deliveries["mine"] = &Delivery{ID: "mine", Title: "Pricing update", Bot: "pip"}
	theirs.Deliveries["theirs"] = &Delivery{ID: "theirs", Title: "Pricing update", Bot: "pip"}
	theirs.Artifacts["shared"] = &Artifact{ID: "shared", Title: "Pricing shared with alice", Bot: "pip", Versions: []Version{{Number: 1, Text: "pricing"}}, Shares: map[string]int{testOwner: 1}}
	s := searchService(t, map[string]*workspace{testOwner: mine, "user:bob": theirs})
	code, res, body := getSearch(t, s, testOwner, "pricing")
	if code != http.StatusOK || len(res.Results) != 1 || res.Results[0].ID != "mine" {
		t.Fatalf("got %d %s", code, body)
	}
	if code, res, _ := getSearch(t, s, "user:carol", "pricing"); code != http.StatusOK || len(res.Results) != 0 || res.Results == nil {
		t.Fatalf("owner without a workspace: %d %+v", code, res)
	}
}

func TestSearchQueryLimits(t *testing.T) {
	w := newWorkspace()
	w.Jobs["j"] = &Job{ID: "j", Title: "pp pp", Outcome: strings.Repeat("a", searchQueryMaxBytes)}
	s := searchService(t, map[string]*workspace{testOwner: w})
	for _, tc := range []struct {
		name, q string
		code    int
		results int
		err     string
	}{
		{name: "empty", q: "", code: http.StatusOK},
		{name: "spaces", q: "   ", code: http.StatusOK},
		{name: "one letter", q: "p", code: http.StatusOK},
		{name: "one two-byte rune", q: "é", code: http.StatusOK},
		{name: "two letters", q: " pp ", code: http.StatusOK, results: 1},
		{name: "at the byte cap", q: strings.Repeat("a", searchQueryMaxBytes), code: http.StatusOK, results: 1},
		{name: "over the byte cap", q: strings.Repeat("a", searchQueryMaxBytes+1), code: http.StatusBadRequest, err: "search for 200 characters or fewer"},
		{name: "invalid UTF-8", q: "\xff\xfe", code: http.StatusBadRequest, err: "invalid search"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, res, body := getSearch(t, s, testOwner, tc.q)
			if code != tc.code || len(res.Results) != tc.results || !strings.Contains(body, tc.err) {
				t.Fatalf("got %d %s", code, body)
			}
			if code == http.StatusOK && (res.Results == nil || res.Query != strings.TrimSpace(tc.q)) {
				t.Fatalf("response: %+v", res)
			}
		})
	}
}

func TestSearchResultLimit(t *testing.T) {
	for _, n := range []int{searchResultLimit, searchResultLimit + 5} {
		w := newWorkspace()
		for i := range n {
			id := fmt.Sprintf("job-%02d", i)
			w.Jobs[id] = &Job{ID: id, Title: "Pricing", Bot: "pip"}
		}
		s := searchService(t, map[string]*workspace{testOwner: w})
		_, res, _ := getSearch(t, s, testOwner, "pricing")
		if len(res.Results) != searchResultLimit || res.Truncated != (n > searchResultLimit) {
			t.Fatalf("%d matches: %d results, truncated %v", n, len(res.Results), res.Truncated)
		}
	}
}

func TestSearchRanksTitlesFirstAndPrefersTheArtifact(t *testing.T) {
	day := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	w := newWorkspace()
	w.Schedules["watch"] = &Schedule{ID: "watch", Title: "Pricing watch", Outcome: "Check pages", Bot: "pip", Next: day}
	w.Artifacts["scan"] = &Artifact{ID: "scan", Title: "Competitor pricing scan", Bot: "pip", Versions: []Version{{Number: 1, Text: "old"}, {Number: 2, Text: "new", Date: day}}}
	w.Jobs["scan"] = &Job{ID: "scan", Title: "Competitor pricing scan", Artifact: "scan", Created: day.Add(time.Hour)}
	w.Deliveries["scan"] = &Delivery{ID: "scan", Title: "Competitor pricing scan", Artifact: "scan", Date: day.Add(time.Hour)}
	w.Deliveries["repricing"] = &Delivery{ID: "repricing", Title: "Repricing notes", Date: day}
	w.Jobs["old"] = &Job{ID: "old", Title: "Weekly report", Outcome: "Look at pricing", Created: day.Add(-time.Hour)}
	w.Jobs["new"] = &Job{ID: "new", Title: "Daily report", Outcome: "Look at pricing", Created: day}
	w.Jobs["b"] = &Job{ID: "b", Title: "Report", Outcome: "pricing", Created: day}
	w.Deliveries["a"] = &Delivery{ID: "a", Title: "Report", Text: "pricing", Date: day}
	w.Jobs["quiet"] = &Job{ID: "quiet", Title: "Nothing here", Outcome: "Nothing"}
	s := searchService(t, map[string]*workspace{testOwner: w})
	_, res, body := getSearch(t, s, testOwner, "PRICING")
	want := []string{"schedule:watch", "artifact:scan", "delivery:repricing", "delivery:a", "job:b", "job:new", "job:old"}
	if got := resultIDs(res); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("order %v, want %v\n%s", got, want, body)
	}
	if res.Results[1].Link != "/artifacts/scan?version=2" || res.Results[1].Snippet != "new" || !res.Results[1].Date.Equal(day) {
		t.Fatalf("artifact result should use its latest version: %+v", res.Results[1])
	}
}

func TestSearchFoldsCaseOnly(t *testing.T) {
	w := newWorkspace()
	w.Jobs["kelvin"] = &Job{ID: "kelvin", Title: "\u212Aelvin scale"} // KELVIN SIGN folds with K and k
	w.Jobs["strasse"] = &Job{ID: "strasse", Title: "Straße"}
	w.Jobs["cafe"] = &Job{ID: "cafe", Title: "cafe\u0301"} // decomposed
	w.Jobs["sigma"] = &Job{ID: "sigma", Title: "ΟΔΥΣΣΕΥΣ"}
	s := searchService(t, map[string]*workspace{testOwner: w})
	for _, tc := range []struct {
		q    string
		want int
	}{
		{"KELVIN", 1},
		{"kelvin", 1},
		{"STRASSE", 0},   // simple folding does not expand ß
		{"caf\u00e9", 0}, // no Unicode normalisation: composed é does not match e + U+0301
		{"οδυσσευσ", 1},
	} {
		if _, res, body := getSearch(t, s, testOwner, tc.q); len(res.Results) != tc.want {
			t.Fatalf("%q: %s", tc.q, body)
		}
	}
}

func TestSearchEscapesLinkIDs(t *testing.T) {
	w := newWorkspace()
	w.Deliveries["a b/c"] = &Delivery{ID: "a b/c", Title: "Pricing"}
	s := searchService(t, map[string]*workspace{testOwner: w})
	if _, res, _ := getSearch(t, s, testOwner, "pricing"); len(res.Results) != 1 || res.Results[0].Link != "/inbox/a%20b%2Fc" {
		t.Fatalf("link: %+v", res.Results)
	}
}

func TestSnippet(t *testing.T) {
	long := strings.Repeat("word ", 100)
	wide := strings.Repeat("日本語 ", 100)
	for _, tc := range []struct {
		name, body, q string
		want          string
		prefix, tail  bool
	}{
		{name: "short body is whole", body: "Check competitor pricing pages", q: "pricing", want: "Check competitor pricing pages"},
		{name: "whitespace collapses", body: "  Check\n\n competitor\tpricing \r\n", q: "pricing", want: "Check competitor pricing"},
		{name: "control runes dropped", body: "Check\x1b[2J pricing\x00", q: "pricing", want: "Check[2J pricing"},
		{name: "title-only match starts at the body", body: long, q: "", tail: true},
		{name: "match near the start", body: "pricing " + long, q: "pricing", tail: true},
		{name: "match near the end", body: long + "pricing", q: "pricing", prefix: true},
		{name: "match in the middle", body: long + "pricing " + long, q: "pricing", prefix: true, tail: true},
		{name: "multi-byte text", body: wide + "pricing " + wide, q: "pricing", prefix: true, tail: true},
		{name: "lead is only whitespace", body: strings.Repeat(" ", 60) + "pricing", q: "pricing", want: "pricing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			offset := -1
			if tc.q != "" {
				offset = newFoldMatcher(tc.q).index(tc.body)
			}
			got := snippet(tc.body, offset)
			n := utf8.RuneCountInString(got)
			if !utf8.ValidString(got) || n > searchSnippetRunes || tc.q != "" && !strings.Contains(got, tc.q) {
				t.Fatalf("snippet %q has %d runes", got, n)
			}
			if tc.want != "" && got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			if strings.HasPrefix(got, "…") != tc.prefix || strings.HasSuffix(got, "…") != tc.tail {
				t.Fatalf("ellipses wrong in %q", got)
			}
			// Trimming a trailing space before the ellipsis can cost one rune.
			if tc.tail && n < searchSnippetRunes-1 {
				t.Fatalf("cut snippet has %d runes, want about %d", n, searchSnippetRunes)
			}
		})
	}
	if got := snippet(long+"pricing "+long, newFoldMatcher("pricing").index(long+"pricing "+long)); !strings.HasPrefix(got, "…"+strings.Repeat("word ", searchSnippetLead/len("word "))) {
		t.Fatalf("lead context: %q", got)
	}
}

func TestSearchSlots(t *testing.T) {
	owners := map[string]*workspace{}
	for i := range searchConcurrency + 1 {
		w := newWorkspace()
		w.Jobs["j"] = &Job{ID: "j", Title: "Pricing"}
		owners[fmt.Sprintf("user:%d", i)] = w
	}
	s := searchService(t, owners)
	hold := func(owner string) {
		t.Helper()
		if _, ok := s.acquireSearch(owner); !ok {
			t.Fatalf("%s could not take a slot", owner)
		}
	}
	busy := func(owner string, want bool) {
		t.Helper()
		code, _, body := getSearch(t, s, owner, "pricing")
		if (code == http.StatusTooManyRequests) != want || want && !strings.Contains(body, errBusy.Error()) || !want && code != http.StatusOK {
			t.Fatalf("%s: got %d %s, want busy %v", owner, code, body, want)
		}
	}
	hold("user:0")
	busy("user:0", true)  // one search per owner
	busy("user:1", false) // another owner is not starved
	if code, _, _ := getSearch(t, s, "user:0", "p"); code != http.StatusOK {
		t.Fatalf("a short query should not need a slot: %d", code)
	}
	for i := 1; i < searchConcurrency; i++ {
		hold(fmt.Sprintf("user:%d", i))
	}
	busy(fmt.Sprintf("user:%d", searchConcurrency), true) // every shared slot taken
	for i := range searchConcurrency {
		s.releaseSearch(fmt.Sprintf("user:%d", i))
	}
	busy("user:0", false)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.searchWorkspace(ctx, "user:0", "pricing"); err == nil {
		t.Fatal("a cancelled request should fail")
	}
	if len(s.searching) != 0 {
		t.Fatalf("slots leaked: %v", s.searching)
	}
}

// One owner keeping their search busy must not refuse another owner.
func TestSearchOwnerCannotStarveOthers(t *testing.T) {
	s := searchService(t, map[string]*workspace{testOwner: pathologicalWorkspace(), "user:bob": newWorkspace()})
	q := strings.Repeat("a", searchQueryMaxBytes-1) + "b"
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range searchConcurrency {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					_, _ = s.searchWorkspace(t.Context(), testOwner, q)
				}
			}
		})
	}
	for range 50 {
		if code, _, body := getSearch(t, s, "user:bob", "pricing"); code != http.StatusOK {
			t.Errorf("bob refused: %d %s", code, body)
		}
	}
	close(stop)
	wg.Wait()
}

// pathologicalWorkspace is the owner-craftable worst case: every job at validateJob's limit, one repeated letter.
func pathologicalWorkspace() *workspace {
	w := newWorkspace()
	body := strings.Repeat("a", 12000)
	for i := range jobLimit {
		id := fmt.Sprintf("job-%03d", i)
		w.Jobs[id] = &Job{ID: id, Title: "Job " + id, Outcome: body, Bot: "pip", State: "queued"}
	}
	return w
}

// repeatedWorkspace is about size bytes of one repeated letter in maximum-size reports.
func repeatedWorkspace(size int) *workspace {
	const report = 128 << 10
	w := newWorkspace()
	text := strings.Repeat("a", report)
	for i := range size / report {
		id := fmt.Sprintf("report-%04d", i)
		w.Artifacts[id] = &Artifact{ID: id, Title: "Report " + id, Bot: "pip", Versions: []Version{{Number: 1, Text: text}}}
	}
	return w
}

func TestSearchCostIsBoundedOnRepeatedText(t *testing.T) {
	// The bound allows for the race detector; without it a search takes tens of milliseconds.
	const bound = 2 * time.Second
	q := strings.Repeat("a", searchQueryMaxBytes-1) + "b"
	for name, w := range map[string]*workspace{"jobs": pathologicalWorkspace(), "32MiB": repeatedWorkspace(32 << 20)} {
		t.Run(name, func(t *testing.T) {
			s := searchService(t, map[string]*workspace{testOwner: w})
			start := time.Now()
			res, err := s.searchWorkspace(t.Context(), testOwner, q)
			if elapsed := time.Since(start); err != nil || elapsed > bound || len(res.Results) != 0 {
				t.Fatalf("%v, %d results, err %v", elapsed, len(res.Results), err)
			}
		})
	}
}

func TestSearchReturnsPartialResultsWhenItsBudgetRunsOut(t *testing.T) {
	w := newWorkspace()
	for i := range 10 {
		id := fmt.Sprintf("job-%d", i)
		w.Jobs[id] = &Job{ID: id, Title: "Pricing " + id}
	}
	s := searchService(t, map[string]*workspace{testOwner: w})
	res, err := s.searchWithin(t.Context(), testOwner, "pricing", time.Nanosecond)
	if err != nil || !res.Truncated || len(res.Results) == len(w.Jobs) || res.Results == nil {
		t.Fatalf("spent budget: %+v, %v", res, err)
	}
	res, err = s.searchWithin(t.Context(), testOwner, "pricing", searchTimeout)
	if err != nil || res.Truncated || len(res.Results) != len(w.Jobs) {
		t.Fatalf("within budget: %d results, truncated %v, %v", len(res.Results), res.Truncated, err)
	}
}

// Run with -race: searches scan a published workspace without the lock while edits replace it.
func TestSearchWhileEditing(t *testing.T) {
	s := searchService(t, nil)
	if err := s.edit(testOwner, func(w *workspace) error {
		w.Jobs["j"] = &Job{ID: "j", Title: "Pricing"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range 50 {
			_ = s.edit(testOwner, func(w *workspace) error {
				w.Jobs["j"].Title = fmt.Sprintf("Pricing %d", i)
				return nil
			})
		}
	})
	for range searchConcurrency {
		wg.Go(func() {
			for range 50 {
				if _, err := s.searchWorkspace(t.Context(), testOwner, "pricing"); err != nil && err != errBusy {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
}

// benchWorkspace holds about size bytes of text in maximum-size reports, with a rare match.
func benchWorkspace(size int) *workspace {
	const report = 128 << 10
	words := []string{"the", "team", "found", "three", "sources", "and", "compared", "their", "figures", "café", "naïve", "résumé", "Quarterly", "SUMMARY", "notes"}
	rng := rand.New(rand.NewPCG(1, 2))
	w := newWorkspace()
	for i := range size / report {
		var b strings.Builder
		for b.Len() < report {
			b.WriteString(words[rng.IntN(len(words))])
			b.WriteByte(' ')
		}
		if i%16 == 0 {
			b.WriteString("pricing")
		}
		id := fmt.Sprintf("report-%04d", i)
		w.Artifacts[id] = &Artifact{ID: id, Title: "Report " + id, Bot: "pip", Versions: []Version{{Number: 1, Text: b.String()}}}
	}
	return w
}

// Cases: a rare first letter, a common one that also folds to LONG S, and a near-match everywhere.
func BenchmarkSearch(b *testing.B) {
	worst := strings.Repeat("a", searchQueryMaxBytes-1) + "b"
	for _, mib := range []int{1, 8, 32} {
		for _, tc := range []struct {
			name string
			w    *workspace
			q    string
		}{
			{"Pricing", benchWorkspace(mib << 20), "Pricing"},
			{"Spreadsheet", benchWorkspace(mib << 20), "Spreadsheet"},
			{"Repeated", repeatedWorkspace(mib << 20), worst},
		} {
			s := searchService(b, map[string]*workspace{testOwner: tc.w})
			b.Run(fmt.Sprintf("%dMiB/%s", mib, tc.name), func(b *testing.B) {
				b.SetBytes(int64(mib << 20))
				b.ReportAllocs()
				for b.Loop() {
					res, err := s.searchWorkspace(b.Context(), testOwner, tc.q)
					if err != nil || res.Truncated {
						b.Fatalf("%v, truncated %v", err, res.Truncated)
					}
				}
			})
		}
	}
}

// hasPrefixFold and equalFoldRune are the reference definition the linear matcher must agree with.
func hasPrefixFold(s, prefix string) bool {
	for prefix != "" {
		if s == "" {
			return false
		}
		pr, pn := utf8.DecodeRuneInString(prefix)
		sr, sn := utf8.DecodeRuneInString(s)
		if !equalFoldRune(sr, pr) {
			return false
		}
		s, prefix = s[sn:], prefix[pn:]
	}
	return true
}

func equalFoldRune(a, b rune) bool {
	for f := unicode.SimpleFold(a); ; f = unicode.SimpleFold(f) {
		if f == b {
			return true
		}
		if f == a {
			return false
		}
	}
}

func TestFoldMatchesAgreeWithTheDefinition(t *testing.T) {
	all := func(s, q string) []int {
		var out []int
		for i := range s {
			if hasPrefixFold(s[i:], q) {
				out = append(out, i)
			}
		}
		return out
	}
	check := func(s, q string) {
		t.Helper()
		m := newFoldMatcher(q)
		want := all(s, q)
		got := slices.Collect(m.matches(s))
		first := -1
		if len(want) > 0 {
			first = want[0]
		}
		if !slices.Equal(got, want) || m.index(s) != first {
			t.Fatalf("matches(%q, %q) = %v (index %d), want %v", s, q, got, m.index(s), want)
		}
	}
	for _, q := range []string{"pricing", "PRICING", "pp", "aab", "abab", "Spreadsheet", "\u212Aelvin", "ΟΔΥΣ", "日本"} {
		for _, s := range []string{"", "pricing", "xxPRicingyy", "PpPpricing", "pricin", "日本PRICING 日本", "spreadsheet \u017Fpreadsheet", "kelvin", "οδυσ", "p", "Pricing pricing", "aaab aab", "ababab"} {
			check(s, q)
		}
	}
	// Large fold sets such as θ ϑ Θ ϴ in a small alphabet, so KMP falls back often.
	for _, alphabet := range [][]rune{[]rune("sSſkK\u212Aθϑϴ Θaé日 "), []rune("aAbB")} {
		rng := rand.New(rand.NewPCG(3, 4))
		text := func(n int) string {
			r := make([]rune, n)
			for i := range r {
				r[i] = alphabet[rng.IntN(len(alphabet))]
			}
			return string(r)
		}
		for range 5000 {
			check(text(rng.IntN(60)), text(1+rng.IntN(6)))
		}
	}
}
