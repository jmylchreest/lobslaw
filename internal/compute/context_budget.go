package compute

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jmylchreest/lobslaw/internal/trace"
	"github.com/jmylchreest/lobslaw/pkg/config"
)

// Context budget defaults. Both are deliberately ON by default: the
// prior behaviour — replay every retained message verbatim, including
// tool results capped at Executor.MaxOutputBytes (10 MB) — makes the
// cost of a conversation quadratic in its length, because every turn
// re-sends every previous turn.
const (
	// DefaultTailTokens is the verbatim-history budget per turn.
	// ~4k leaves room for the system prompt, tools, and the model's
	// reply inside a 32k window while still covering several
	// multi-tool exchanges.
	DefaultTailTokens = 4000
	// Keep recent exchanges verbatim while leaving most of the window for the prompt and live work.
	tailWindowPercent    = 12
	minDerivedTailTokens = 1000
	maxDerivedTailTokens = 64000
	// DefaultHistoryToolResultBytes is how much of a REPLAYED tool
	// result survives. The turn that produced it always sees it in
	// full; on later turns the model needs to know what ran and
	// roughly what came back, not the other 9.9 MB.
	DefaultHistoryToolResultBytes = 512
)

// ContextBudget bounds replayed history; fitContextWindow separately fits the whole request to a declared window.
//
// It is a budget, not a limit: the numbers are estimates (see
// estimateTokens) and the provider enforces the real context window.
// Being approximately right cheaply beats being exactly right by
// vendoring a tokenizer per model family.
type ContextBudget struct {
	// TailTokens is the soft target for estimated replay tokens.
	// 0 disables the soft cut.
	TailTokens int

	// HistoryToolResultBytes truncates replayed tool results to this
	// many bytes, with a marker naming what was dropped. 0 disables
	// elision.
	HistoryToolResultBytes int

	// ResponseReserveTokens is kept free for the reply when a provider declares its context window.
	ResponseReserveTokens int

	// TurnCheckpoints opts into saving progress before fitting withholds tool output.
	TurnCheckpoints bool

	// A file or live override, including zero, takes precedence over window sizing.
	deriveTail bool
}

// DefaultContextBudget returns the fixed fallback for an unknown window.
func DefaultContextBudget() ContextBudget {
	return ContextBudget{
		TailTokens:             DefaultTailTokens,
		HistoryToolResultBytes: DefaultHistoryToolResultBytes,
		ResponseReserveTokens:  DefaultResponseReserveTokens,
	}
}

// ContextBudgetFromConfig preserves explicit replay caps, including zero,
// and allows the dispatch window to size an omitted tail.
func ContextBudgetFromConfig(cfg config.ContextConfig) ContextBudget {
	out := DefaultContextBudget()
	out.deriveTail = cfg.TailTokens == nil
	if cfg.TailTokens != nil {
		out.TailTokens = *cfg.TailTokens
	}
	if cfg.HistoryToolResultBytes != nil {
		out.HistoryToolResultBytes = *cfg.HistoryToolResultBytes
	}
	if cfg.ResponseReserveTokens != nil {
		out.ResponseReserveTokens = *cfg.ResponseReserveTokens
	}
	out.TurnCheckpoints = cfg.TurnCheckpoints
	return out
}

// WithTailTokens applies a live override with the same precedence as file config.
func (b ContextBudget) WithTailTokens(tokens int) ContextBudget {
	b.TailTokens = tokens
	b.deriveTail = false
	return b
}

func (b ContextBudget) forWindow(window int) ContextBudget {
	if b.deriveTail && window > 0 {
		// Above this window the clamp binds, so multiplication stays bounded.
		window = min(window, maxDerivedTailTokens*100)
		b.TailTokens = min(maxDerivedTailTokens, max(minDerivedTailTokens, window*tailWindowPercent/100))
	}
	return b
}

// turnReplay locates the replay prefix. The full history is available
// until a provider responds, so a backup can apply its own soft target.
type turnReplay struct {
	history    []Message
	budget     ContextBudget
	start, end int
}

func replayStart(prefix []Message) int {
	start := 0
	if len(prefix) > 0 && prefix[0].Role == "system" {
		start++
	}
	if start < len(prefix) && prefix[start].Seq == 0 && prefix[start].TurnID == "" &&
		strings.HasPrefix(prefix[start].Content, replaySummaryPrefix) {
		start++
	}
	return start
}

func (a *Agent) prepareReplay(ctx context.Context, req ChatRequest, entry ProviderEntry) ChatRequest {
	r := req.replay
	window := entry.ContextWindow(req.Model)
	if r == nil || window <= 0 {
		return req
	}
	history := req.Messages[r.start:r.end]
	if r.budget.deriveTail {
		history = r.budget.forWindow(window).Apply(r.history)
		req.Messages = slices.Concat(req.Messages[:r.start], history, req.Messages[r.end:])
	}
	reserve := a.cfg.ContextBudget.ResponseReserveTokens
	window = knownContextWindow(entry, req.Model, reserve)
	if window <= 0 || !slices.ContainsFunc(history, func(m Message) bool { return m.Seq != 0 }) ||
		estimateMessages(req.Messages)+estimateToolDefinitions(req.Tools) <= contextUsableTokens(window, reserve) {
		return req
	}
	// Give tool output elision a chance before omitting uncovered history.
	fitted, fit, err := fitContextWindow(req.Messages, req.Tools, window, reserve)
	if err == nil {
		return req
	}
	end := r.start + len(history)
	plan := (ContextBudget{}).planHistory(fitted[r.start:end])
	remaining := fit.estimatedAfter
	cut := 0
	for _, group := range plan.groups {
		if remaining <= fit.usable {
			break
		}
		cut = group.end
		remaining -= group.tokens
	}
	_, turnID := trace.FromContext(ctx)
	a.cfg.Logger.Warn("agent: replay trimmed to fit the context window while summary coverage is pending",
		"turn_id", turnID, "label", entry.Label, "window_tokens", window, "dropped_messages", cut)
	req.Messages = slices.Concat(req.Messages[:r.start], history[cut:], req.Messages[end:])
	return req
}

// Apply elides replayed tool output, then trims complete groups. Durable
// rows arrived after the stored summary watermark, so they survive a soft cut.
func (b ContextBudget) Apply(history []Message) []Message {
	plan := b.planHistory(history)
	cut := plan.tailCut(b.TailTokens)
	for i, m := range history[:cut] {
		if m.Seq != 0 {
			cut = plan.groupStart(i)
			break
		}
	}
	return completeToolRounds(plan.messages[cut:])
}

type historyGroup struct {
	start, end, tokens int
}

type historyPlan struct {
	messages []Message
	groups   []historyGroup
}

func (b ContextBudget) planHistory(history []Message) historyPlan {
	plan := historyPlan{messages: history}
	if b.HistoryToolResultBytes > 0 {
		plan.messages = elideToolResults(history, b.HistoryToolResultBytes)
	}
	for start := 0; start < len(history); {
		end := start + 1
		if id := history[start].TurnID; id != "" {
			for end < len(history) && history[end].TurnID == id {
				end++
			}
		} else {
			// Legacy tool results can extend an untagged group. A tagged
			// row starts its own group even if retention left it orphaned.
			for end < len(history) && history[end].TurnID == "" && history[end].Role == "tool" {
				end++
			}
		}
		plan.groups = append(plan.groups, historyGroup{
			start: start, end: end, tokens: estimateMessages(completeToolRounds(plan.messages[start:end])),
		})
		start = end
	}
	return plan
}

func (p historyPlan) tailCut(tokens int) int {
	if tokens <= 0 {
		return 0
	}
	for _, group := range slices.Backward(p.groups) {
		tokens -= group.tokens
		if tokens < 0 {
			// Keep at least the latest group even when it alone crosses the soft target.
			if group.end == len(p.messages) {
				return group.start
			}
			return group.end
		}
	}
	return 0
}

func (p historyPlan) groupStart(index int) int {
	for _, group := range p.groups {
		if index < group.end {
			return group.start
		}
	}
	return len(p.messages)
}

// prefix returns the last complete group at or below the given row count.
func (p historyPlan) prefix(limit int) (end, tokens int) {
	for _, group := range p.groups {
		if group.end > limit {
			break
		}
		end, tokens = group.end, tokens+group.tokens
	}
	return end, tokens
}

// elideToolResults copies history, truncating oversized tool-result
// bodies. Non-tool messages pass through untouched — user and
// assistant text is the cheap part and the part the model reasons
// over.
func elideToolResults(history []Message, maxBytes int) []Message {
	var out []Message
	copied := false
	for i, m := range history {
		if m.Role != "tool" {
			continue
		}
		elided, ok := withholdToolOutput(m.Content, maxBytes)
		if !ok {
			continue
		}
		if !copied {
			out = make([]Message, len(history))
			copy(out, history)
			copied = true
		}
		out[i].Content = elided
	}
	if !copied {
		return history
	}
	return out
}

// completeToolRounds removes orphan results and incomplete batches left by
// legacy retention or a stopped turn. The original rows remain available to fold.
func completeToolRounds(messages []Message) []Message {
	var out []Message
	for i := 0; i < len(messages); {
		message := messages[i]
		switch {
		case message.Role == "tool":
			i++
		case len(message.ToolCalls) != 0:
			end := i + 1
			for end < len(messages) && messages[end].Role == "tool" && messages[end].TurnID == message.TurnID {
				end++
			}
			if results, ok := toolRoundResults(message, messages[i+1:end]); ok {
				out = append(out, message)
				out = append(out, results...)
			} else if message.Content != "" {
				message.ToolCalls = nil
				out = append(out, message)
			}
			i = end
		default:
			out = append(out, message)
			i++
		}
	}
	return out
}

func toolRoundResults(call Message, results []Message) ([]Message, bool) {
	var matched []Message
	for _, result := range results {
		if slices.ContainsFunc(call.ToolCalls, func(c ToolCall) bool { return c.ID == result.ToolCallID && c.ID != "" }) &&
			!slices.ContainsFunc(matched, func(m Message) bool { return m.ToolCallID == result.ToolCallID }) {
			matched = append(matched, result)
		}
	}
	return matched, len(matched) == len(call.ToolCalls)
}

// truncateAtRune clips s to at most n bytes, backing off to the last
// character boundary rather than cutting one in half.
//
// Every byte budget in this package is a rough bound, so losing up to
// three more bytes costs nothing — while splitting a multi-byte
// character produces U+FFFD in the middle of text the model then reads
// back as conversation. Non-Latin scripts are expected traffic here:
// the soul layer ships a ten-language detector.
func truncateAtRune(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// estimateTokens approximates a message's cost without a tokenizer.
//
// Four bytes per token is the usual English rule of thumb; the
// per-message constant covers role framing and delimiters, which
// dominate for short messages. Every model family tokenizes
// differently, so exactness here would be false precision — the
// budget just needs to be in the right order of magnitude.
func estimateTokens(m Message) int {
	const perMessageOverhead = 4
	n := len(m.Content) / estimatedBytesPerToken
	for _, tc := range m.ToolCalls {
		n += (len(tc.Name) + len(tc.Arguments)) / estimatedBytesPerToken
		n += perMessageOverhead
	}
	if m.ToolCallID != "" {
		n += perMessageOverhead
	}
	return n + perMessageOverhead
}

// String renders the budget for logs.
func (b ContextBudget) String() string {
	var parts []string
	if b.TailTokens > 0 {
		parts = append(parts, fmt.Sprintf("tail=%dtok", b.TailTokens))
	} else {
		parts = append(parts, "tail=unbounded")
	}
	if b.HistoryToolResultBytes > 0 {
		parts = append(parts, fmt.Sprintf("tool_result=%dB", b.HistoryToolResultBytes))
	} else {
		parts = append(parts, "tool_result=full")
	}
	return strings.Join(parts, " ")
}
