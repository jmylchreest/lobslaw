package memory

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// lexicalStopwords are low-signal words that generate too many hits to
// be useful. Conservative list — only the absolute worst offenders.
var lexicalStopwords = map[string]bool{
	"the": true, "and": true, "for": true, "but": true, "are": true,
	"was": true, "were": true, "has": true, "have": true, "had": true,
	"can": true, "you": true, "your": true, "this": true, "that": true,
	"what": true, "how": true, "why": true, "when": true, "where": true,
	"who": true, "which": true, "with": true, "from": true, "there": true,
	"then": true, "them": true, "they": true, "their": true, "will": true,
	"would": true, "could": true, "should": true, "about": true, "some": true,
	"all": true, "any": true, "not": true, "yes": true, "just": true,
}

// isSpaceFreeScript identifies scripts whose letters need no intervening word spaces.
func isSpaceFreeScript(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Thai)
}

// lexicalQueryFields splits space-free script runs into overlapping character bigrams, retaining singletons.
func lexicalQueryFields(query string) []string {
	fields := strings.Fields(strings.ToLower(query))
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		for len(field) > 0 {
			first, _ := utf8.DecodeRuneInString(field)
			spaceFree := isSpaceFreeScript(first)
			end := len(field)
			for i, r := range field {
				if isSpaceFreeScript(r) != spaceFree {
					end = i
					break
				}
			}
			run := field[:end]
			field = field[end:]
			if !spaceFree {
				out = append(out, run)
				continue
			}
			runes := []rune(run)
			if len(runes) < lexicalBigramRunes {
				out = append(out, run)
				continue
			}
			for i := 0; i+lexicalBigramRunes <= len(runes); i++ {
				out = append(out, string(runes[i:i+lexicalBigramRunes]))
			}
		}
	}
	return out
}

// TokeniseQuery lowercases words and script bigrams, preserving order while dropping short words and stopwords.
func TokeniseQuery(query string) []string {
	fields := lexicalQueryFields(query)
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		// Strip trailing punctuation the user types casually.
		f = strings.Trim(f, ".,!?;:'\"()[]、。，！？；：「」『』（）【】")
		if len(f) < minLexicalWordBytes {
			continue
		}
		// Contractions reduced to their head word BEFORE the stopword
		// check, or the list silently fails on the forms people
		// actually type. "what" is a stopword and "what's" was not, so
		// "what's new?" kept a term the identical question "what is
		// new?" drops — and the stopword list looked complete while
		// leaking every apostrophe form in it.
		//
		// The head word is also the right token to SEARCH for when it
		// survives: a possessive like "john's" should match "john".
		if head, ok := strings.CutSuffix(f, "'s"); ok && len(head) >= minLexicalWordBytes {
			f = head
		} else if head, ok := strings.CutSuffix(f, "n't"); ok && len(head) >= minLexicalWordBytes {
			f = head
		}
		if lexicalStopwords[f] {
			continue
		}
		out = append(out, f)
	}
	return out
}

// IndexAtWordStart returns where tok first appears in hay at the start
// of a word, or -1.
//
// This was strings.Contains, which matches anywhere — including inside
// a longer word. That is not a near-miss, it is a different word:
// "hey" matched "they", so the greeting "Hey you there?" scored a
// PERFECT 1.0 against any record containing "they", of which there are
// many in ordinary prose. Every short message had a hidden supply of
// spurious full-marks matches.
//
// Anchored at the start rather than at both ends, so the accidental
// prefix behaviour survives deliberately: "run" should still find
// "running", and this package has no stemmer to recover that if the
// match were made exact. What it no longer does is match a suffix or
// an interior, which is where every false positive came from.
//
// Space-free scripts (Han, kana, Hangul, Thai) have no word boundary to
// anchor on, so a match touching one is accepted anywhere (#477).
func IndexAtWordStart(hay, tok []byte) int {
	first, _ := utf8.DecodeRune(tok)
	for i := 0; i+len(tok) <= len(hay); {
		j := bytes.Index(hay[i:], tok)
		if j < 0 {
			return -1
		}
		at := i + j
		if at == 0 {
			return 0
		}
		// The rune BEFORE the match decides it. Decoded rather than
		// indexed by byte: a multi-byte letter before the match is
		// still a letter, and treating its trailing byte as a
		// non-letter would let "hey" match "théy".
		prev, _ := utf8.DecodeLastRune(hay[:at])
		if isSpaceFreeScript(first) || isSpaceFreeScript(prev) || !unicode.IsLetter(prev) && !unicode.IsDigit(prev) {
			return at
		}
		i = at + 1
	}
	return -1
}

// lexicalNeedles converts terms once per query so matching allocates nothing per record.
func lexicalNeedles(terms []string) [][]byte {
	out := make([][]byte, len(terms))
	for i, t := range terms {
		out[i] = []byte(t)
	}
	return out
}

// appendLower appends src lowercased as strings.ToLower would, into a buffer the caller reuses.
func appendLower(dst, src []byte) []byte {
	for len(src) > 0 {
		if c := src[0]; c < utf8.RuneSelf {
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			dst = append(dst, c)
			src = src[1:]
			continue
		}
		r, size := utf8.DecodeRune(src)
		dst = utf8.AppendRune(dst, unicode.ToLower(r))
		src = src[size:]
	}
	return dst
}

// LexicalHit is an episodic record and how many query terms it matched.
type LexicalHit struct {
	Record  *lobslawv1.EpisodicRecord
	Matches int
}

// LexicalSearch returns the readable episodic records containing the most
// terms at a word start, best first. Like vectorSearch it scans only the
// fields it reads into reused buffers and loads just the survivors, so
// allocation tracks the result rather than the corpus. Quarantine is the
// caller's filter: passive recall applies it, memory_search does not.
func LexicalSearch(ctx context.Context, store *Store, terms []string, limit int, audience Audience, tagFilter string) ([]LexicalHit, error) {
	if len(terms) == 0 || limit <= 0 {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	needles := lexicalNeedles(terms)
	// Saturating, so a caller's huge limit cannot wrap negative.
	keep := limit + min(lexicalHydrateSpares, math.MaxInt-limit)
	// Capped like newTopK, so a huge limit allocates nothing until records match.
	top := make([]lexicalCandidate, 0, min(keep, DefaultSearchLimit))
	var entry episodicScanEntry
	var hay []byte
	scanned := 0
	err := store.ForEachBytes(BucketEpisodicRecords, func(key, raw []byte) error {
		if scanned++; scanned%searchCancelCheckInterval == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		// An undecodable record has always been skipped rather than failing the search.
		if entry.decode(raw, tagFilter) != nil || tagFilter != "" && !entry.tagged {
			return nil
		}
		// Ownership first, as in vectorSearch: an unreadable record is never lowercased or matched.
		if !audience.allowsRetention(entry.retention) || !audienceAllows(audience, entry.owner, entry.visibility, entry.sessionRef) {
			return nil
		}
		// The space keeps event's last word from running into context's first.
		hay = appendLower(append(appendLower(hay[:0], entry.event), ' '), entry.context)
		matches := 0
		for _, n := range needles {
			if IndexAtWordStart(hay, n) >= 0 {
				matches++
			}
		}
		if matches == 0 {
			return nil
		}
		c := lexicalCandidate{key: key, matches: matches, importance: entry.importance, tsNano: entry.tsNano}
		if slot := rankedSlot(top, keep, c, compareLexical); slot >= 0 {
			c.key = bytes.Clone(key)
			top = insertRanked(top, keep, slot, c)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return hydrateLexical(ctx, store, top, limit, audience, tagFilter)
}

// lexicalHydrateSpares are kept beyond limit for records the scan accepts and the full load then drops.
const lexicalHydrateSpares = 2

// lexicalCandidate is a scan survivor and the fields that order it.
type lexicalCandidate struct {
	key        []byte
	matches    int
	importance int32
	tsNano     int64
}

// compareLexical orders more matches first, then importance, then newer, then key so ties never flap.
func compareLexical(a, b lexicalCandidate) int {
	return cmp.Or(
		cmp.Compare(b.matches, a.matches),
		cmp.Compare(b.importance, a.importance),
		cmp.Compare(b.tsNano, a.tsNano),
		bytes.Compare(a.key, b.key),
	)
}

// hydrateLexical loads up to limit survivors in order, re-checking each in case it changed after the scan.
func hydrateLexical(ctx context.Context, store *Store, top []lexicalCandidate, limit int, audience Audience, tagFilter string) ([]LexicalHit, error) {
	hits := make([]LexicalHit, 0, min(limit, len(top)))
	for _, c := range top {
		if len(hits) == limit {
			break
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		raw, err := store.Get(BucketEpisodicRecords, string(c.key))
		if err != nil {
			if errors.Is(err, types.ErrNotFound) {
				continue
			}
			return nil, fmt.Errorf("load episodic record %s: %w", c.key, err)
		}
		rec := &lobslawv1.EpisodicRecord{}
		if err := proto.Unmarshal(raw, rec); err != nil {
			continue
		}
		if !audience.AllowsEpisodic(rec) || tagFilter != "" && !slices.Contains(rec.Tags, tagFilter) {
			continue
		}
		hits = append(hits, LexicalHit{Record: rec, Matches: c.matches})
	}
	return hits, nil
}

// EpisodicRecord field numbers the lexical scan reads, pinned by
// TestEpisodicScanEntryMatchesEpisodicRecordWireFormat.
const (
	episodicFieldEvent      = 2
	episodicFieldContext    = 3
	episodicFieldImportance = 4
	episodicFieldTimestamp  = 5
	episodicFieldTags       = 6
	episodicFieldOwner      = 9
	episodicFieldVisibility = 10
	episodicFieldSessionRef = 11
)

// episodicScanEntry holds views into one record's plaintext, valid only
// inside the ForEachBytes callback that decoded it.
type episodicScanEntry struct {
	retention                         lobslawv1.Retention
	event, context, owner, sessionRef []byte
	importance                        int32
	tsNano                            int64
	visibility                        lobslawv1.Visibility
	tagged                            bool
}

func (e *episodicScanEntry) decode(b []byte, tagFilter string) error {
	*e = episodicScanEntry{}
	var seconds, nanos int64
	for len(b) > 0 {
		f, err := nextWireField(b)
		if err != nil {
			return err
		}
		b = f.rest
		switch {
		case f.is(episodicFieldRetention, protowire.VarintType):
			e.retention = lobslawv1.Retention(f.varint)
		case f.is(episodicFieldEvent, protowire.BytesType):
			e.event = f.bytes
		case f.is(episodicFieldContext, protowire.BytesType):
			e.context = f.bytes
		case f.is(episodicFieldImportance, protowire.VarintType):
			e.importance = int32(f.varint)
		case f.is(episodicFieldTimestamp, protowire.BytesType):
			// The last occurrence wins, unlike proto's merge; proto.Marshal never splits it and it only breaks ties.
			if seconds, nanos, err = decodeTimestamp(f.bytes); err != nil {
				return err
			}
		case f.is(episodicFieldTags, protowire.BytesType):
			e.tagged = e.tagged || string(f.bytes) == tagFilter
		case f.is(episodicFieldOwner, protowire.BytesType):
			e.owner = f.bytes
		case f.is(episodicFieldVisibility, protowire.VarintType):
			e.visibility = lobslawv1.Visibility(f.varint)
		case f.is(episodicFieldSessionRef, protowire.BytesType):
			e.sessionRef = f.bytes
		}
	}
	e.tsNano = seconds*1e9 + nanos
	return nil
}
