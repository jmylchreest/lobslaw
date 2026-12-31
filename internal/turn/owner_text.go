package turn

import (
	"regexp"
	"strings"
	"sync"

	logfilter "github.com/jmylchreest/slog-logfilter"

	"github.com/jmylchreest/lobslaw/internal/logging"
)

const (
	keyGap = `(?:\s|\\+[nrt])*`
	// A value ends at a blank, quote, bracket, backslash or separator.
	ownerValue = `([A-Za-z0-9._~+/=%@:*^#?-][A-Za-z0-9._~+/=%@:!*^#?-]*)`
)

// Groups: what stays, the value, and a call's bracket.
var (
	ownerNames = credentialNames() + `|x[_ -]?api[_ -]?key|x[_ -]?auth[_ -]?token|x[_ -]?amz[_ -]?security[_ -]?token|bot[_ -]?token`
	ownerField = regexp.MustCompile(`(?i)^(?:` + ownerNames + `)$`)
	// Full key lines only, so a nearby command stays visible.
	ownerKey = regexp.MustCompile(`(-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----` +
		`(?:` + keyGap + `Proc-Type:[ \t]*[0-9],ENCRYPTED` + keyGap + `DEK-Info:[ \t]*[A-Z0-9-]+,[0-9A-F]+)?` + keyGap + `)` +
		`([A-Za-z0-9+/]{60,}={0,2}(?:` + keyGap + `[A-Za-z0-9+/]{60,}={0,2})*)(\(?)`)
	ownerNamed = regexp.MustCompile(`(?i)(\b(?:` + ownerNames + `)\b(?:\\*["'])?` +
		`(?:[ \t]*:[ \t]*(?:\\*["'])?(?:(?:bearer|basic|token|apikey|bot)[ \t]+)?|[:=]=?(?:\\*["'])?|[ \t]+==?[ \t]*(?:\\*["'])?))` + ownerValue + `(\(?)`)
	ownerBearer  = regexp.MustCompile(`(?i)(\b(?:bearer|basic)[ \t]+)` + ownerValue + `(\(?)`)
	ownerLogin   = regexp.MustCompile(`(?i)(\bhttps?://)([A-Za-z0-9._~+=%:!*-]+)()@`)
	ownerBotPath = regexp.MustCompile(`(/bot)([0-9]+(?::|%3[aA])[A-Za-z0-9_-]+)(\(?)`)
	ownerShape   = regexp.MustCompile(`()(\b[0-9]{5,}(?::|%3[aA])[A-Za-z0-9_-]{20,}\b` +
		`|\b(?:gh[pousr]_[A-Za-z0-9]{16,}|sk-[A-Za-z0-9_-]{16,}|xox[baprs]-[A-Za-z0-9-]{10,})\b)(\(?)`)
	ownerCard = regexp.MustCompile(`()(\b[0-9](?:-?[0-9]){12,18}\b)(\(?)`)
	// Words and paths after a blank, which a shell might run.
	ownerPlainWord = regexp.MustCompile(`^(?:[a-z]+|[./~].*)$`)
	// Words that say a secret comes next, so they stay.
	ownerCue = regexp.MustCompile(`(?i)(?:-----BEGIN|\b(?:bearer|basic|digest|user[_ -]?name|user[_ -]?id|` + ownerNames + `)[:=]*)$`)
	// Text a shell keeps in one word, blanks and all.
	ownerJoined = regexp.MustCompile(`(?s)\\.|'[^']*'|"(?:\\.|[^"\\])*"|` + "`[^`]*`" + `|\([^()]*\)|\{[^{}]*\}`)
)

// credentialNames is the log rule's list without the names of people.
func credentialNames() string {
	for _, rule := range logfilter.DefaultSanitiserRules() {
		if rule.KeyPattern != "" && rule.Pattern == "" {
			return strings.NewReplacer("(?i)^(", "", ")$", "", "user[_ -]?name|", "", "user[_ -]?id|", "").Replace(rule.KeyPattern)
		}
	}
	panic("turn: no credential names to hide")
}

// OwnerText hides only secret values, and says if it hid any.
func OwnerText(text string) (string, bool) {
	random := func(_ int, _, value string) bool { return looksRandom(value) }
	plain := hideValues(ownerKey, text, random)
	joined := sync.OnceValue(func() string {
		return ownerJoined.ReplaceAllStringFunc(plain, func(s string) string { return strings.Repeat("_", len(s)) })
	})
	shown := hideValues(ownerNamed, plain, func(start int, before, value string) bool {
		before = strings.TrimRight(before, `\"'`)
		if strings.TrimRight(before, " \t") == before {
			return true
		}
		apart := joined()[start+len(before)-1] != '_'
		return !ownerPlainWord.MatchString(value) && !runsNext(plain[:start]) && !(apart && runsNext(joined()[:start]))
	})
	shown = hideValues(ownerBearer, shown, random)
	for _, rule := range []*regexp.Regexp{ownerLogin, ownerBotPath, ownerShape} {
		shown = hideValues(rule, shown, func(int, string, string) bool { return true })
	}
	shown = hideValues(ownerCard, shown, func(_ int, _, value string) bool { return logging.SanitizeText(value) != value })
	return shown, shown != text
}

// OwnerParameter hides a credential's whole value, else any secrets inside it.
func OwnerParameter(name, value string) (string, bool) {
	if ownerField.MatchString(name) && value != "" {
		return logfilter.Redaction, value != logfilter.Redaction
	}
	return OwnerText(value)
}

// hideValues hides each value that secret agrees to and no bracket follows.
func hideValues(rule *regexp.Regexp, text string, secret func(start int, before, value string) bool) string {
	var out strings.Builder
	copied := 0
	for _, m := range rule.FindAllStringSubmatchIndex(text, -1) {
		value := text[m[4]:m[5]]
		if cue := ownerCue.FindStringIndex(value); cue != nil {
			value = value[:cue[0]]
		}
		if value != "" && m[6] == m[7] && secret(m[2], text[m[2]:m[3]], value) {
			out.WriteString(text[copied:m[4]])
			out.WriteString(logfilter.Redaction)
			copied = m[4] + len(value)
		}
	}
	out.WriteString(text[copied:])
	return out.String()
}

// runsNext is true where a shell would run the next word.
func runsNext(text string) bool {
	start := strings.LastIndexAny(text, " \t\r\n;|&(") + 1
	before, word := strings.TrimRight(text[:start], " \t"), text[start:]
	return strings.HasSuffix(before, ">") || strings.HasSuffix(before, "<") ||
		strings.ContainsAny(word, "=<>") && !strings.ContainsAny(word, `"'`)
}

// looksRandom tells a long token from a command, word or path.
func looksRandom(s string) bool {
	mixed := strings.ToLower(s) != s && strings.ToUpper(s) != s
	return !strings.HasPrefix(s, "/") && strings.ContainsAny(s, "0123456789") && (len(s) >= 32 || len(s) >= 16 && mixed)
}
