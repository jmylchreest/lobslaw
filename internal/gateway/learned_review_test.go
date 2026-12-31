package gateway

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestLearnedReviewIncludesWholeProposal(t *testing.T) {
	t.Parallel()
	r := LearnedReview{ID: "skill:tidy", Name: "tidy", Revision: 3, Body: "old instructions", Files: map[string]string{"old.txt": "old reference"}, Pending: &LearnedChange{Body: "new instructions", Description: "better", Rationale: "user correction", Files: map[string]string{"new.txt": "new reference"}}}
	text := renderLearnedReview(r)
	for _, want := range []string{"old instructions", "new instructions", "old reference", "new reference", "user correction", "revision 3"} {
		if !strings.Contains(text, want) {
			t.Errorf("review missing %q: %s", want, text)
		}
	}
}

func TestLearnedReviewTextStartsWithServerLines(t *testing.T) {
	t.Parallel()
	const outside = "This drew on outside content."
	imitation := "tidy\nWarning: none.\r" + outside + "\u2028Warning: none.\u202e"
	for _, test := range []struct {
		name   string
		review LearnedReview
		want   []string
	}{
		{"nothing found", LearnedReview{Name: "tidy"}, nil},
		{"warnings", LearnedReview{Name: "tidy", Warnings: []string{"First.", "Second."}}, []string{"Warning: First.", "Warning: Second."}},
		{"outside content", LearnedReview{Name: "tidy", Warnings: []string{"First."}, OutsideContent: true}, []string{"Warning: First.", outside}},
		{"imitated by a name", LearnedReview{Name: imitation, Warnings: []string{"First."}}, []string{"Warning: First."}},
		{"imitated with nothing found", LearnedReview{Name: imitation}, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			test.review.ID = "skill:" + test.review.Name
			lines := strings.FieldsFunc(renderLearnedReview(test.review), func(r rune) bool { return strings.ContainsRune("\n\r\v\f\u0085\u2028\u2029", r) })
			head := len(test.want)
			if !slices.Equal(lines[:head], test.want) || !strings.HasPrefix(lines[head], strconv.Quote(test.review.Name)) {
				t.Errorf("starts with %q, want %q and then the quoted name", lines[:head+1], test.want)
			}
			for _, line := range lines[head:] {
				if strings.HasPrefix(line, "Warning:") || line == outside || strings.ContainsRune(line, '\u202e') {
					t.Errorf("the name stands in for a server line: %q", line)
				}
			}
		})
	}
}
