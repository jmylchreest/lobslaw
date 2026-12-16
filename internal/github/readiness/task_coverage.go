package readiness

import (
	"cmp"
	"encoding/json/v2"
	"iter"
	"slices"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/promptguard"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// Coverage bounds and vocabulary.
const (
	// ToolFile is the only tool whose receipts prove coverage: it is pinned by ref and reports the window it read.
	ToolFile        = "github_file"
	maxWindowsPerRd = 256
	stdoutPrefix    = "[stdout]\n"
	untrustedOpen   = "<untrusted source=\"tool:" + ToolFile + ":output\">\n"
	untrustedClose  = "\n</untrusted>\n"
)

// Coverage is what a task's trusted receipts prove it read for one plan.
type Coverage struct {
	// Covered and Missing hold "head:path", "base:path" and "rules:path" entries in plan order.
	Covered []string
	Missing []string
	// CallIDs are the receipts that contributed, sorted and bounded.
	CallIDs []string
	// Uncertain is true when any receipt has an unknown outcome.
	Uncertain bool
}

// readKey is one file at one commit, so equal head and base pins share a read.
type readKey struct{ sha, path string }

type window struct{ start, end, total int }

type fileArgs struct {
	Owner string `json:"owner"`
	Repo  string `json:"repo"`
	Path  string `json:"path"`
	Ref   string `json:"ref"`
}

type fileEnvelope struct {
	Path       string `json:"path"`
	Ref        string `json:"ref"`
	StartLine  *int   `json:"start_line"`
	EndLine    *int   `json:"end_line"`
	TotalLines *int   `json:"total_lines"`
	Truncated  *bool  `json:"truncated"`
}

// CoverageFromTask counts only executed github_file receipts pinned to the plan's head or base SHA whose output is our own envelope; the transcript is never read.
func CoverageFromTask(plan Plan, receipts iter.Seq[*pb.TurnToolInvocation]) Coverage {
	need := make(map[readKey]struct{}, len(plan.Head)+len(plan.Base)+len(plan.Rules))
	for _, p := range plan.Head {
		need[readKey{plan.Key.Head, p}] = struct{}{}
	}
	for _, p := range slices.Concat(plan.Base, plan.Rules) {
		need[readKey{plan.Key.Base, p}] = struct{}{}
	}
	var out Coverage
	seen := make(map[readKey][]window, len(need))
	calls := make(map[string]struct{})
	for r := range receipts {
		switch r.GetExecutionStatus() {
		case turn.ReceiptUnknown:
			out.Uncertain = true
			continue
		case turn.ReceiptExecuted:
		default:
			continue
		}
		key, w, ok := plan.readOf(r)
		if !ok {
			continue
		}
		if _, wanted := need[key]; !wanted || len(seen[key]) >= maxWindowsPerRd {
			continue
		}
		seen[key] = append(seen[key], w)
		calls[r.GetCallId()] = struct{}{}
	}
	covered := make(map[readKey]bool, len(seen))
	for key, windows := range seen {
		covered[key] = coversFile(windows)
	}
	out.mark(plan, covered)
	for id := range calls {
		if len(out.CallIDs) < memory.MaxReviewCallIDs && id != "" && len(id) <= memory.MaxReviewShortBytes {
			out.CallIDs = append(out.CallIDs, id)
		}
	}
	slices.Sort(out.CallIDs)
	return out
}

func (c *Coverage) mark(plan Plan, covered map[readKey]bool) {
	add := func(sha, label, path string) {
		entry := label + ":" + path
		if covered[readKey{sha, path}] {
			c.Covered = append(c.Covered, entry)
		} else {
			c.Missing = append(c.Missing, entry)
		}
	}
	for _, p := range plan.Head {
		add(plan.Key.Head, sideHead, p)
	}
	for _, p := range plan.Base {
		add(plan.Key.Base, sideBase, p)
	}
	for _, p := range plan.Rules {
		add(plan.Key.Base, sideRules, p)
	}
}

// readOf returns the file window a receipt proves, or false for anything not exactly a pinned, error-free github_file read of this repository.
func (p Plan) readOf(r *pb.TurnToolInvocation) (readKey, window, bool) {
	if r.GetToolName() != ToolFile || r.GetExitCode() != 0 || r.GetError() != "" {
		return readKey{}, window{}, false
	}
	var args fileArgs
	// A redacted path stands for any raw path that redacts the same way, so it proves nothing.
	if json.Unmarshal([]byte(r.GetArgs()), &args) != nil || !p.sameRepository(args.Owner, args.Repo) || strings.Contains(args.Path, promptguard.RedactedMarker) {
		return readKey{}, window{}, false
	}
	if args.Ref != p.Key.Head && args.Ref != p.Key.Base {
		return readKey{}, window{}, false
	}
	body, ok := envelopeBody(r.GetOutput())
	if !ok {
		return readKey{}, window{}, false
	}
	var env fileEnvelope
	if json.Unmarshal(body, &env) != nil || env.Path != args.Path || env.Ref != args.Ref || env.StartLine == nil || env.EndLine == nil || env.TotalLines == nil || env.Truncated == nil {
		return readKey{}, window{}, false
	}
	w := window{*env.StartLine, *env.EndLine, *env.TotalLines}
	if !w.valid() || *env.Truncated != (w.start > 1 || w.end < w.total) {
		return readKey{}, window{}, false
	}
	return readKey{args.Ref, args.Path}, w, true
}

func (p Plan) sameRepository(owner, repo string) bool {
	o, r, ok := strings.Cut(p.Key.Repo, "/")
	return ok && strings.EqualFold(owner, o) && strings.EqualFold(repo, r)
}

// valid accepts the empty-file window (all zero) or 1 <= start <= end <= total.
func (w window) valid() bool {
	if w.total == 0 {
		return w.start == 0 && w.end == 0
	}
	return w.start >= 1 && w.start <= w.end && w.end <= w.total
}

// envelopeBody strips our own stdout and untrusted wrapper; the closing tag is the last one, since delimiters inside content are neutralised.
func envelopeBody(output string) ([]byte, bool) {
	rest, ok := strings.CutPrefix(output, stdoutPrefix)
	if !ok {
		return nil, false
	}
	rest, ok = strings.CutPrefix(rest, untrustedOpen)
	if !ok {
		return nil, false
	}
	body, tail, ok := strings.CutLast(rest, untrustedClose)
	if !ok || strings.TrimSpace(tail) != "" {
		return nil, false
	}
	return []byte(body), true
}

// coversFile is true when every window agrees on the total and together they span 1..total.
func coversFile(windows []window) bool {
	total := windows[0].total
	for _, w := range windows {
		if w.total != total {
			return false
		}
	}
	if total == 0 {
		return true
	}
	slices.SortFunc(windows, func(a, b window) int { return cmp.Compare(a.start, b.start) })
	next := 1
	for _, w := range windows {
		if w.start > next {
			return false
		}
		next = max(next, w.end+1)
	}
	return next > total
}
