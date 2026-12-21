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

// ContextWindowError reports a request whose non-reducible parts cannot fit the provider's context window.
type ContextWindowError struct {
	Window          int
	Reserve         int
	Usable          int
	Estimated       int
	ToolDefinitions int
}

func (e *ContextWindowError) Error() string {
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
		if messages[i].Role != "tool" {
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
		return nil, fit, &ContextWindowError{Window: window, Reserve: reserve, Usable: usable, Estimated: total, ToolDefinitions: toolTokens}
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
	if err != nil {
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
			if _, withheld := cutWithheldMarker(message.Content); withheld > 0 {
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
func (a *Agent) trustFloor(route *Route) types.TrustTier {
	return effectiveFloor(FloorOf(a.cfg.Soul), route)
}

// chainStart is the provider label this turn's dispatch begins at.
func (a *Agent) chainStart(ctx context.Context) string {
	if route := RouteFrom(ctx); route != nil && route.StartLabel != "" {
		return route.StartLabel
	}
	return a.cfg.PrimaryLabel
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
