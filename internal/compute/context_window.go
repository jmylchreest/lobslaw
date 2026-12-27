package compute

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/trace"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

const (
	// DefaultResponseReserveTokens is the context window space kept free for the reply.
	DefaultResponseReserveTokens = 4096
	// contextHeadroomPercent covers the byte-per-token estimate undercounting code, JSON and non-Latin text.
	contextHeadroomPercent = 25
	// withheldToolResultMinBytes is the head of a tool result kept when the rest is withheld.
	withheldToolResultMinBytes = 256
	// withheldMarkerFormat states how much of a tool result the model was not shown.
	withheldMarkerFormat = "[%d bytes of this tool result were withheld from this request and not shown; call the tool again with a narrower request if they are needed]\n"
	// withheldMarkerDigits bounds the byte count a marker can carry, so only a result's tail is searched for one.
	withheldMarkerDigits = 20
	// estimatedToolDefinitionOverhead covers the framing a provider adds around each tool definition.
	estimatedToolDefinitionOverhead = 8
)

var withheldMarkerPattern = regexp.MustCompile(`\[(\d+) bytes of this tool result were withheld from this request and not shown; call the tool again with a narrower request if they are needed\]\n$`)

// untrustedClosers are the closing lines toolResultMessage can end a tool result with.
var untrustedClosers = []string{"\n</untrusted>\n", "\n</untrusted-user>\n"}

// ContextWindowError reports a fit refusal or an upstream context-length rejection.
type ContextWindowError struct {
	Window           int
	Reserve          int
	Usable           int
	Estimated        int
	ToolDefinitions  int
	Breakdown        turn.ContextBreakdown
	ProviderRejected bool
}

func (e *ContextWindowError) Error() string {
	if e.ProviderRejected {
		return fmt.Sprintf("provider rejected the request length (estimated %d prompt tokens)", e.Estimated)
	}
	return fmt.Sprintf("request needs about %d tokens but only %d fit a %d-token context window after %d reserved for the reply and %d%% estimation headroom; "+
		"tool definitions take about %d and every tool result is already reduced, so shorten the system prompt or compute.context.tail_tokens, offer fewer tools, or raise the provider's context_tokens",
		e.Estimated, e.Usable, e.Window, e.Reserve, contextHeadroomPercent, e.ToolDefinitions)
}

// contextFit describes how a request was reduced to fit its window.
type contextFit struct {
	window          int
	reserve         int
	usable          int
	estimatedBefore int
	estimatedAfter  int
	shortened       int
}

// fitContextWindow withholds the oldest tool output until the whole request fits; it never mutates messages.
func fitContextWindow(messages []Message, tools []Tool, window, reserve int) ([]Message, contextFit, error) {
	usable := contextUsableTokens(window, reserve)
	toolTokens := estimateToolDefinitions(tools)
	total := toolTokens + estimateMessages(messages)
	fit := contextFit{window: window, reserve: reserve, usable: usable, estimatedBefore: total, estimatedAfter: total}
	if total <= usable {
		return messages, fit, nil
	}
	out, copied := messages, false
	for i := range messages {
		if total <= usable {
			break
		}
		if messages[i].Role != "tool" || pendingRecoveryResult(messages[i]) {
			continue
		}
		// Repeats because the marker and per-token rounding can leave the first cut a few tokens short.
		for shortened := false; total > usable; {
			excess := (total - usable) * estimatedBytesPerToken
			body := toolResultBody(out[i].Content)
			next, ok := withholdToolOutput(out[i].Content, max(withheldToolResultMinBytes, len(body)-excess-len(withheldMarkerFormat)))
			if !ok {
				break
			}
			if !copied {
				out, copied = slices.Clone(messages), true
			}
			before := estimateTokens(out[i])
			out[i].Content = next
			total += estimateTokens(out[i]) - before
			if !shortened {
				shortened = true
				fit.shortened++
			}
		}
	}
	fit.estimatedAfter = total
	if total > usable {
		return out, fit, &ContextWindowError{Window: window, Reserve: reserve, Usable: usable, Estimated: total, ToolDefinitions: toolTokens}
	}
	return out, fit, nil
}

func contextUsableTokens(window, reserve int) int {
	return (window - reserve) * (100 - contextHeadroomPercent) / 100
}

func estimateMessages(messages []Message) int {
	n := 0
	for _, message := range messages {
		n += estimateTokens(message)
	}
	return n
}

// withholdToolOutput keeps the first keep bytes of a tool result's body, inside its untrusted block, and marks the rest withheld.
func withholdToolOutput(content string, keep int) (string, bool) {
	if len(content) <= keep {
		return "", false
	}
	content, withheld := cutWithheldMarker(content)
	header, body, closer := splitToolResult(content)
	if len(body) <= keep {
		return "", false
	}
	kept := truncateAtRune(body, keep)
	withheld += len(body) - len(kept)
	return header + kept + closer + fmt.Sprintf(withheldMarkerFormat, withheld), true
}

// toolResultBody returns the tool output inside a result's untrusted block, without any withheld marker.
func toolResultBody(content string) string {
	content, _ = cutWithheldMarker(content)
	_, body, _ := splitToolResult(content)
	return body
}

// cutWithheldMarker removes a marker that follows a closed untrusted block and returns the bytes it reported withheld.
func cutWithheldMarker(content string) (string, int) {
	tailStart := max(0, len(content)-len(withheldMarkerFormat)-withheldMarkerDigits)
	loc := withheldMarkerPattern.FindStringSubmatchIndex(content[tailStart:])
	if loc == nil || !isWrappedToolResult(content[:tailStart+loc[0]]) {
		return content, 0
	}
	withheld, _ := strconv.Atoi(content[tailStart+loc[2] : tailStart+loc[3]])
	return content[:tailStart+loc[0]], withheld
}

// splitToolResult separates an untrusted block's opening line and closing tag from its body; unwrapped content is all body.
func splitToolResult(content string) (header, body, closer string) {
	if !isWrappedToolResult(content) {
		return "", content, ""
	}
	open, rest, _ := strings.Cut(content, "\n")
	for _, c := range untrustedClosers {
		if trimmed, ok := strings.CutSuffix(rest, c[1:]); ok {
			return open + "\n", strings.TrimSuffix(trimmed, "\n"), c
		}
	}
	return "", content, ""
}

// isWrappedToolResult reports whether content is one untrusted block, whose body cannot contain a closing tag.
func isWrappedToolResult(content string) bool {
	if !strings.HasPrefix(content, "<untrusted") || !strings.Contains(content, "\n") {
		return false
	}
	for _, c := range untrustedClosers {
		if strings.HasSuffix(content, c) {
			return true
		}
	}
	return false
}

// estimateToolDefinitions approximates what the tool list costs on every request.
func estimateToolDefinitions(tools []Tool) int {
	n := 0
	for _, t := range tools {
		n += (len(t.Name)+len(t.Description)+len(t.Parameters))/estimatedBytesPerToken + estimatedToolDefinitionOverhead
	}
	return n
}

// contextWindowIncompleteText tells the person a turn stopped because its request no longer fits, and how to carry on.
const contextWindowIncompleteText = "I stopped before going further: this conversation and what I've gathered no longer fit the model's context window, so nothing more was sent or run. Start a new conversation, or ask for a narrower part of the work, to continue."

// fitAttempt fits req to a known context window and holds the reply to the reserve left for it.
func (a *Agent) fitAttempt(ctx context.Context, req ChatRequest, entry ProviderEntry) (ChatRequest, contextFit, error) {
	reserve := a.cfg.ContextBudget.ResponseReserveTokens
	window := knownContextWindow(entry, req.Model, reserve)
	if window <= 0 {
		return req, contextFit{}, nil
	}
	fitted, fit, err := fitContextWindow(req.Messages, req.Tools, window, reserve)
	if err != nil && slices.ContainsFunc(req.Messages, isTurnCheckpoint) {
		// A checkpoint cannot be shortened, and must not stop a request that fits without it.
		a.cfg.Logger.Warn("agent: checkpoint left out to fit the context window", "label", entry.Label, "window_tokens", window)
		fitted, fit, err = fitContextWindow(withoutCheckpoints(req.Messages), req.Tools, window, reserve)
	}
	if windowErr, ok := err.(*ContextWindowError); ok {
		live := fitted
		if req.contextFollowup {
			// A forced wrap-up appends a user-role nudge to the active turn.
			live = live[:len(live)-1]
		}
		windowErr.Breakdown = promptBreakdown(fitted, windowErr.ToolDefinitions, currentTurnStart(live), req.recalledContext)
		split := windowErr.Breakdown
		_, turnID := trace.FromContext(ctx)
		a.cfg.Logger.Warn("agent: request exceeds context window",
			"turn_id", turnID, "task_id", TaskIDFrom(ctx), "label", entry.Label,
			"window_tokens", fit.window, "reserve_tokens", fit.reserve, "usable_tokens", fit.usable,
			"estimated_prompt_tokens", fit.estimatedAfter, "system_prompt_tokens", split.SystemPrompt,
			"tool_definition_tokens", split.ToolDefinitions, "recalled_context_tokens", split.RecalledContext,
			"summary_tokens", split.Summary, "replayed_history_tokens", split.ReplayedHistory,
			"live_evidence_tokens", split.LiveEvidence)
		return req, fit, err
	}
	if fit.shortened > 0 {
		_, turnID := trace.FromContext(ctx)
		a.cfg.Logger.Warn("agent: tool output withheld to fit the context window",
			"turn_id", turnID, "task_id", TaskIDFrom(ctx), "label", entry.Label, "window_tokens", fit.window, "usable_tokens", fit.usable,
			"estimated_tokens_before", fit.estimatedBefore, "estimated_tokens_after", fit.estimatedAfter,
			"headroom_percent", contextHeadroomPercent, "results_shortened", fit.shortened)
	}
	req.Messages, req.MaxTokens = fitted, reserve
	return req, fit, nil
}

// promptBreakdown uses the same estimator as fitting, after any tool output
// and checkpoints have been withheld. Recall shares the live user message's
// framing, so only the incremental token cost is assigned to recall.
func promptBreakdown(messages []Message, tools, start int, recall string) turn.ContextBreakdown {
	split := turn.ContextBreakdown{ToolDefinitions: tools}
	prefix := 0
	if len(messages) > 0 && messages[0].Role == "system" {
		split.SystemPrompt = estimateTokens(messages[0])
		prefix++
	}
	if prefix < start && strings.HasPrefix(messages[prefix].Content, replaySummaryPrefix) {
		split.Summary = estimateTokens(messages[prefix])
		prefix++
	}
	split.ReplayedHistory = estimateMessages(messages[prefix:max(prefix, start)])
	split.LiveEvidence = estimateMessages(messages[max(prefix, start):])
	if start < len(messages) && messages[start].Role == "user" {
		live := messages[start]
		before := estimateTokens(live)
		live.Content = withoutRecall(live.Content, recall)
		split.RecalledContext = before - estimateTokens(live)
		split.LiveEvidence -= split.RecalledContext
	}
	return split
}

func withoutRecall(content, recall string) string {
	if recall != "" {
		if content == recall {
			return ""
		}
		if after, ok := strings.CutPrefix(content, recall+"\n\n"); ok {
			return after
		}
	}
	// An approval resume can render fresh recall that differs from the
	// saved request. The original injected memory blocks carry their source.
	for strings.HasPrefix(content, `<untrusted source="memory:recall `) {
		_, after, ok := strings.Cut(content, "\n</untrusted>")
		if !ok {
			break
		}
		content = strings.TrimPrefix(after, "\n")
		if after, ok := strings.CutPrefix(content, "\n"); ok {
			return after
		}
	}
	return content
}

func (e *ContextWindowError) usage() *turn.ContextUsage {
	return &turn.ContextUsage{
		PromptTokens: e.Estimated, WindowTokens: e.Window, ReserveTokens: e.Reserve,
		Approximate: true, Overflow: &e.Breakdown,
	}
}

func (fit contextFit) usage(reported int, messages []Message) *turn.ContextUsage {
	if fit.window <= 0 {
		return nil
	}
	usage := &turn.ContextUsage{
		PromptTokens:  reported,
		WindowTokens:  fit.window,
		ReserveTokens: fit.reserve,
		Approximate:   reported <= 0,
	}
	if usage.Approximate {
		usage.PromptTokens = fit.estimatedAfter
	}
	usage.ToolOutputWithheld = fit.shortened > 0 || containsWithheldToolOutput(messages)
	return usage
}

// Earlier rounds may already have shortened tool results that this request still carries.
func containsWithheldToolOutput(messages []Message) bool {
	for _, message := range messages {
		if message.Role == "tool" {
			if _, withheld := cutWithheldMarker(message.Content); withheld > 0 || toolResultBody(message.Content) == recoveredToolResultMarker {
				return true
			}
		}
	}
	return false
}

func knownContextWindow(entry ProviderEntry, model string, reserve int) int {
	window := entry.ContextWindow(model)
	if entry.ContextTokens > 0 || reserve > 0 && window > reserve {
		return window
	}
	return 0
}

// trustFloor is the lowest provider trust tier this turn's dispatch may use.
func (a *Agent) trustFloor(ctx context.Context, route *Route) types.TrustTier {
	return effectiveFloor(ctx, FloorOf(a.cfg.Soul), route)
}

// chainStart is the provider label this turn's dispatch begins at.
func (a *Agent) chainStart(ctx context.Context) string {
	if route := RouteFrom(ctx); route != nil && route.StartLabel != "" {
		return route.StartLabel
	}
	return a.cfg.PrimaryLabel
}

// pinContextWindow fixes a detected window for one attempt, so a recheck cannot split its stages across two budgets.
func (entry ProviderEntry) pinContextWindow(model string) ProviderEntry {
	if entry.ContextTokens <= 0 && entry.contextDetection != nil {
		entry.ContextTokens, entry.contextDetection = entry.ContextWindow(model), nil
	}
	return entry
}

// ContextWindow returns the configured window or cached detection for the provider's model.
func (entry ProviderEntry) ContextWindow(model string) int {
	if entry.ContextTokens > 0 {
		return entry.ContextTokens
	}
	if entry.contextDetection != nil && (model == "" || model == entry.contextDetection.client.model) {
		return int(entry.contextDetection.tokens.Load())
	}
	return 0
}
