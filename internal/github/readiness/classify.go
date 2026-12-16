package readiness

import "strings"

// Reply is the deterministic class of an author comment.
type Reply int

// Reply classes; anything outside the fixed vocabulary is ambiguous and grants nothing.
const (
	ReplyAmbiguous Reply = iota
	ReplyPositive
	ReplyNegative
)

// maxReplyBytes bounds a comment that can be classified; longer text is ambiguous.
const maxReplyBytes = 200

var (
	positiveReplies = map[string]bool{
		"ready": true, "ready for review": true, "ready for re review": true, "pr ready": true, "please review": true,
		"please re review": true, "ptal": true, "done": true, "fixed": true, "addressed": true, "updated": true,
		"all addressed": true, "comments addressed": true, "feedback addressed": true, "re review please": true,
	}
	negativeReplies = map[string]bool{
		"not ready": true, "not yet": true, "wip": true, "work in progress": true, "do not review": true, "dont review": true,
		"please wait": true, "wait": true, "hold off": true, "needs work": true, "still working on it": true, "not ready yet": true,
	}
)

// Classify returns the class of a comment by whole-text match against a fixed vocabulary; the text is never followed.
func Classify(body string) Reply {
	if len(body) > maxReplyBytes {
		return ReplyAmbiguous
	}
	phrase := normalise(body)
	switch {
	case positiveReplies[phrase]:
		return ReplyPositive
	case negativeReplies[phrase]:
		return ReplyNegative
	}
	return ReplyAmbiguous
}

// normalise lowercases, turns every non-alphanumeric run into one space and drops apostrophes.
func normalise(s string) string {
	var b strings.Builder
	space := false
	for _, r := range strings.ToLower(s) {
		switch {
		case r == '\'' || r == '’':
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			space = false
			b.WriteRune(r)
		default:
			space = true
		}
	}
	return b.String()
}
