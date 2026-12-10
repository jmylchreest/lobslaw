package hearth

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// searchQueryMaxBytes bounds a search query; longer ones are refused.
	searchQueryMaxBytes = 200
	// searchQueryMinRunes is the shortest query searched, so a first letter alone returns nothing.
	searchQueryMinRunes = 2
	// searchResultLimit is the most results one search returns.
	searchResultLimit = 20
	// searchSnippetRunes caps a snippet, including any ellipses.
	searchSnippetRunes = 160
	// searchSnippetLead is how many runes of context precede a body match.
	searchSnippetLead = 40
	// searchConcurrency caps searches per Service; each owner may have only one in flight.
	searchConcurrency = 4
	// searchTimeout bounds one search's work; on expiry the results so far return as truncated.
	searchTimeout = 250 * time.Millisecond
)

const searchEllipsis = '…'

var (
	errBusy        = errors.New("search is busy; try again")
	errSearchLong  = fmt.Errorf("search for %d characters or fewer", searchQueryMaxBytes)
	errSearchValid = errors.New("invalid search")
	// errSearchBudget marks a search's own deadline, telling it from a cancelled request.
	errSearchBudget = errors.New("search work budget spent")
)

// SearchKind is the type of record a search result points at.
type SearchKind string

const (
	SearchArtifact SearchKind = "artifact"
	SearchDelivery SearchKind = "delivery"
	SearchJob      SearchKind = "job"
	SearchSchedule SearchKind = "schedule"
)

// searchKindOrder breaks ties between equally ranked results of the same date.
var searchKindOrder = [...]SearchKind{SearchArtifact, SearchDelivery, SearchJob, SearchSchedule}

// SearchResult is one record matching a workspace search.
type SearchResult struct {
	Type    SearchKind `json:"type"`
	ID      string     `json:"id"`
	Title   string     `json:"title"`
	Snippet string     `json:"snippet"` // plain text; render as text, never as HTML or Markdown
	Link    string     `json:"link"`    // Hearth-relative route path, starts with "/"
	Bot     string     `json:"bot"`
	Date    time.Time  `json:"date"`
}

// SearchResponse is what GET /v1/hearth/search returns.
type SearchResponse struct {
	Query     string         `json:"query"`
	Results   []SearchResult `json:"results"`
	Truncated bool           `json:"truncated"`
}

// Search rank, best first.
const (
	rankTitlePrefix = iota
	rankTitleWord
	rankTitle
	rankBody
)

// searchHit refers into the published workspace; nothing is copied until it is returned.
type searchHit struct {
	kind     SearchKind
	id       string
	title    string
	body     string
	bot      string
	date     time.Time
	version  int    // artifact version linked to
	artifact string // the artifact a job or delivery produced
	rank     int
	offset   int // byte offset of the body match, or -1
}

func (s *Service) search(w http.ResponseWriter, r *http.Request, owner string) {
	res, err := s.searchWorkspace(r.Context(), owner, r.URL.Query().Get("q"))
	result(w, res, err)
}

func (s *Service) searchWorkspace(ctx context.Context, owner, raw string) (SearchResponse, error) {
	return s.searchWithin(ctx, owner, raw, searchTimeout)
}

func (s *Service) searchWithin(ctx context.Context, owner, raw string, budget time.Duration) (SearchResponse, error) {
	q := strings.TrimSpace(raw)
	if !utf8.ValidString(q) {
		return SearchResponse{}, errSearchValid
	}
	if len(q) > searchQueryMaxBytes {
		return SearchResponse{}, errSearchLong
	}
	res := SearchResponse{Query: q, Results: []SearchResult{}}
	if utf8.RuneCountInString(q) < searchQueryMinRunes {
		return res, nil
	}
	ws, ok := s.acquireSearch(owner)
	if !ok {
		return SearchResponse{}, errBusy
	}
	defer s.releaseSearch(owner)
	if ws == nil {
		return res, nil
	}
	ctx, cancel := context.WithTimeoutCause(ctx, budget, errSearchBudget)
	defer cancel()
	// Published workspaces are replaced, never changed in place, so this scan needs no lock.
	hits, partial, err := searchHits(ctx, ws, newFoldMatcher(q))
	if err != nil {
		return SearchResponse{}, err
	}
	slices.SortFunc(hits, func(a, b searchHit) int {
		return cmp.Or(
			cmp.Compare(a.rank, b.rank),
			b.date.Compare(a.date),
			cmp.Compare(slices.Index(searchKindOrder[:], a.kind), slices.Index(searchKindOrder[:], b.kind)),
			cmp.Compare(a.id, b.id),
		)
	})
	res.Truncated = partial
	if len(hits) > searchResultLimit {
		hits, res.Truncated = hits[:searchResultLimit], true
	}
	res.Results = make([]SearchResult, 0, len(hits))
	for _, h := range hits {
		res.Results = append(res.Results, SearchResult{Type: h.kind, ID: h.id, Title: h.title, Snippet: snippet(h.body, h.offset), Link: h.link(), Bot: h.bot, Date: h.date})
	}
	return res, nil
}

// acquireSearch takes the owner's slot and a shared slot, reading the workspace under the same lock.
func (s *Service) acquireSearch(owner string) (*workspace, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, busy := s.searching[owner]; busy || len(s.searching) >= searchConcurrency {
		return nil, false
	}
	if s.searching == nil {
		s.searching = make(map[string]struct{}, searchConcurrency)
	}
	s.searching[owner] = struct{}{}
	return s.state[owner], true
}

func (s *Service) releaseSearch(owner string) {
	s.mu.Lock()
	delete(s.searching, owner)
	s.mu.Unlock()
}

func (h searchHit) link() string {
	id := url.PathEscape(h.id)
	switch h.kind {
	case SearchArtifact:
		return "/artifacts/" + id + "?version=" + strconv.Itoa(h.version)
	case SearchDelivery:
		return "/inbox/" + id
	case SearchJob:
		return "/jobs/" + id
	default:
		return "/schedules"
	}
}

// searchHits drops jobs and deliveries whose artifact matched; on budget expiry it returns partial hits, on cancel the error.
func searchHits(ctx context.Context, w *workspace, m foldMatcher) (hits []searchHit, partial bool, err error) {
	matched := map[string]bool{}
	add := func(h searchHit) {
		rank, ok := m.titleRank(h.title)
		h.offset = m.index(h.body)
		if !ok {
			if h.offset < 0 {
				return
			}
			rank = rankBody
		}
		h.rank = rank
		if h.kind == SearchArtifact {
			matched[h.id] = true
		}
		hits = append(hits, h)
	}
	for _, a := range w.Artifacts {
		if ctx.Err() != nil {
			break
		}
		h := searchHit{kind: SearchArtifact, id: a.ID, title: a.Title, bot: a.Bot}
		if n := len(a.Versions); n > 0 {
			v := a.Versions[n-1]
			h.body, h.date, h.version = v.Text, v.Date, v.Number
		}
		add(h)
	}
	for _, d := range w.Deliveries {
		if ctx.Err() != nil {
			break
		}
		add(searchHit{kind: SearchDelivery, id: d.ID, title: d.Title, body: d.Text, bot: d.Bot, date: d.Date, artifact: d.Artifact})
	}
	for _, j := range w.Jobs {
		if ctx.Err() != nil {
			break
		}
		add(searchHit{kind: SearchJob, id: j.ID, title: j.Title, body: j.Outcome, bot: j.Bot, date: j.Created, artifact: j.Artifact})
	}
	for _, a := range w.Schedules {
		if ctx.Err() != nil {
			break
		}
		add(searchHit{kind: SearchSchedule, id: a.ID, title: a.Title, body: a.Outcome, bot: a.Bot, date: a.Next})
	}
	if ctx.Err() != nil {
		if !errors.Is(context.Cause(ctx), errSearchBudget) {
			return nil, false, context.Cause(ctx)
		}
		partial = true
	}
	return slices.DeleteFunc(hits, func(h searchHit) bool { return h.artifact != "" && matched[h.artifact] }), partial, nil
}

// foldMatcher is linear-time KMP over canonical simple folds with IndexByte skips; not safe for concurrent use.
type foldMatcher struct {
	q     []rune // the query, each rune replaced by its canonical fold
	fail  []int  // KMP failure function over q
	lead  []byte // the distinct first UTF-8 bytes of every rune folding to q[0]
	next  []int  // scratch: the next offset of each lead byte
	start []int  // scratch ring: byte offsets of the last len(q) runes read
}

// foldCanon is the smallest rune in r's fold orbit, so KMP can compare single runes.
func foldCanon(r rune) rune {
	if r < utf8.RuneSelf {
		if 'a' <= r && r <= 'z' {
			return r - ('a' - 'A')
		}
		return r
	}
	c := r
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		c = min(c, f)
	}
	return c
}

func newFoldMatcher(q string) foldMatcher {
	var m foldMatcher
	for _, r := range q {
		m.q = append(m.q, foldCanon(r))
	}
	m.fail = make([]int, len(m.q))
	for i, k := 1, 0; i < len(m.q); i++ {
		for k > 0 && m.q[i] != m.q[k] {
			k = m.fail[k-1]
		}
		if m.q[i] == m.q[k] {
			k++
		}
		m.fail[i] = k
	}
	var buf [utf8.UTFMax]byte
	first := m.q[0]
	for f := first; ; {
		utf8.EncodeRune(buf[:], f)
		if !slices.Contains(m.lead, buf[0]) {
			m.lead = append(m.lead, buf[0])
		}
		if f = unicode.SimpleFold(f); f == first {
			break
		}
	}
	m.next = make([]int, len(m.lead))
	m.start = make([]int, len(m.q))
	return m
}

// matches yields each match offset in s, overlaps included; skips land on lead bytes, so on rune boundaries.
func (m foldMatcher) matches(s string) iter.Seq[int] {
	return func(yield func(int) bool) {
		for k, b := range m.lead {
			m.next[k] = strings.IndexByte(s, b)
		}
		state, read := 0, 0
		for pos := 0; pos < len(s); {
			if state == 0 {
				if pos = m.nextLead(s, pos); pos < 0 {
					return
				}
			}
			r, size := utf8.DecodeRuneInString(s[pos:])
			c := foldCanon(r)
			for state > 0 && m.q[state] != c {
				state = m.fail[state-1]
			}
			if m.q[state] == c {
				state++
			}
			m.start[read%len(m.q)] = pos
			read++
			pos += size
			if state == len(m.q) {
				if !yield(m.start[(read-len(m.q))%len(m.q)]) {
					return
				}
				state = m.fail[state-1]
			}
		}
	}
}

// nextLead is the first lead-byte offset at or after pos, or -1, caching so no byte is scanned twice.
func (m foldMatcher) nextLead(s string, pos int) int {
	i := -1
	for k, b := range m.lead {
		if n := m.next[k]; n >= 0 && n < pos {
			if j := strings.IndexByte(s[pos:], b); j >= 0 {
				m.next[k] = pos + j
			} else {
				m.next[k] = -1
			}
		}
		if n := m.next[k]; n >= 0 && (i < 0 || n < i) {
			i = n
		}
	}
	return i
}

// index is the byte offset of the first match in s, or -1.
func (m foldMatcher) index(s string) int {
	for i := range m.matches(s) {
		return i
	}
	return -1
}

// titleRank is the best rank of any match in a title.
func (m foldMatcher) titleRank(title string) (int, bool) {
	best, found := rankTitle, false
	for i := range m.matches(title) {
		if i == 0 {
			return rankTitlePrefix, true
		}
		found = true
		if prev, _ := utf8.DecodeLastRuneInString(title[:i]); !unicode.IsLetter(prev) && !unicode.IsDigit(prev) {
			best = rankTitleWord
		}
	}
	return best, found
}

// snippet is body around offset (or its start at -1), whitespace collapsed, controls dropped, ellipsis at cuts.
func snippet(body string, offset int) string {
	start := 0
	if offset > 0 {
		start = offset
		for range searchSnippetLead {
			if start == 0 {
				break
			}
			_, n := utf8.DecodeLastRuneInString(body[:start])
			start -= n
		}
	}
	out := make([]rune, 0, searchSnippetRunes)
	cut := start > 0 && strings.TrimSpace(body[:start]) != ""
	if cut {
		out = append(out, searchEllipsis)
	}
	space, more := false, false
	for _, r := range body[start:] {
		switch {
		case unicode.IsSpace(r):
			space = len(out) > 0 && out[len(out)-1] != searchEllipsis
			continue
		case unicode.IsControl(r):
			continue
		}
		need := 1
		if space {
			need = 2
		}
		if len(out)+need > searchSnippetRunes {
			more = true
			break
		}
		if space {
			out = append(out, ' ')
			space = false
		}
		out = append(out, r)
	}
	if more {
		// Make room for the closing ellipsis, without ending on a space.
		out = out[:min(len(out), searchSnippetRunes-1)]
		for len(out) > 0 && out[len(out)-1] == ' ' {
			out = out[:len(out)-1]
		}
		out = append(out, searchEllipsis)
	}
	return string(out)
}
