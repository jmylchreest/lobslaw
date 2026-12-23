package turn

import (
	"context"
	"strings"
	"sync/atomic"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// ConnectorTool centralises the connector families that can return private owner data.
func ConnectorTool(name string) bool {
	return strings.HasPrefix(name, "calendar_") || strings.HasPrefix(name, "github_")
}

// PrivateReadTool names builtins that read the owner's stored data; such a turn is gated but never stored as private.
func PrivateReadTool(name string) bool {
	switch name {
	case "memory_search", "memory_recent",
		"inbox_list", "inbox_read",
		"read_file", "list_files", "glob", "grep",
		"session_search", "session_list", "session_read",
		"commitment_list", "schedule_list", "schedule_get", "learned_list",
		"dream_recap", "watch_list", "soul_get", "slack_search", "slack_read_channel",
		// A delegated reply can carry the owner's data back into this turn.
		"ask_bot":
		return true
	}
	return false
}

// CombineProvenance keeps the strictest tier: derived, then unknown, then clean.
func CombineProvenance(values ...pb.ConnectorProvenance) pb.ConnectorProvenance {
	out := ProvenanceClean
	for _, value := range values {
		switch value {
		case ProvenanceDerived:
			return ProvenanceDerived
		case ProvenanceClean:
		default:
			if out == ProvenanceClean {
				out = ProvenanceUnknown
			}
		}
	}
	return out
}

// MessagesProvenance preserves the tool-name defence for historical transcripts too.
func MessagesProvenance(messages []Message) pb.ConnectorProvenance {
	out := ProvenanceClean
	for _, message := range messages {
		if message.Role == "system" {
			continue
		}
		out = CombineProvenance(out, message.ConnectorProvenance)
		for _, call := range message.ToolCalls {
			if ConnectorTool(call.Name) {
				return ProvenanceDerived
			}
		}
	}
	return out
}

type provenanceKey struct{}
type provenanceState struct {
	value       atomic.Int32
	exposed     atomic.Pointer[string]
	privateRead atomic.Bool
}

// WithProvenance gives each turn its own accumulator; children explicitly return their state.
func WithProvenance(ctx context.Context, value pb.ConnectorProvenance) context.Context {
	state := &provenanceState{}
	state.value.Store(int32(CombineProvenance(value)))
	return context.WithValue(ctx, provenanceKey{}, state)
}

// ProvenanceFrom never treats the absence of trusted runner metadata as proof of cleanliness.
func ProvenanceFrom(ctx context.Context) pb.ConnectorProvenance {
	if state, ok := ctx.Value(provenanceKey{}).(*provenanceState); ok {
		return pb.ConnectorProvenance(state.value.Load())
	}
	// Absence means legacy unknown, so learning still applies the existing tool-name checks.
	return ProvenanceUnknown
}

// IncludeProvenance can only restrict a turn; tool arguments and message text never enter here.
func IncludeProvenance(ctx context.Context, value pb.ConnectorProvenance) {
	if state, ok := ctx.Value(provenanceKey{}).(*provenanceState); ok {
		for {
			old := state.value.Load()
			next := CombineProvenance(pb.ConnectorProvenance(old), value)
			if state.value.CompareAndSwap(old, int32(next)) {
				return
			}
		}
	}
}

// ExposureFrom reads only trusted runner state, never tool arguments or model text.
func ExposureFrom(ctx context.Context) bool {
	if state, ok := ctx.Value(provenanceKey{}).(*provenanceState); ok {
		return state.exposed.Load() != nil
	}
	return false
}

// IncludeExposure shares the provenance accumulator and can only make a turn stricter.
func IncludeExposure(ctx context.Context, exposed bool, source ...string) {
	if exposed {
		if state, ok := ctx.Value(provenanceKey{}).(*provenanceState); ok {
			var name string
			if len(source) > 0 {
				name = source[0]
			} else if current, ok := ctx.Value(exposureToolKey{}).(exposureTool); ok && current.state == state {
				name = current.name
			}
			state.exposed.CompareAndSwap(nil, &name)
		}
	}
}

// MessagesExposure carries exposure independently of any model-generated content.
func MessagesExposure(messages []Message) bool {
	for _, message := range messages {
		if message.Role != "system" && message.UntrustedExposure {
			return true
		}
	}
	return false
}

// IncludePrivateRead flags the turn as having read owner data; it can only make a turn stricter.
func IncludePrivateRead(ctx context.Context) {
	if state, ok := ctx.Value(provenanceKey{}).(*provenanceState); ok {
		state.privateRead.Store(true)
	}
}

// PrivateReadFrom reports the turn-scoped private read flag; false when the context has no turn state.
func PrivateReadFrom(ctx context.Context) bool {
	if state, ok := ctx.Value(provenanceKey{}).(*provenanceState); ok {
		return state.privateRead.Load()
	}
	return false
}

// MessagesPrivateRead reports a stored private-read result that returned output; a proposed or failed call does not count.
func MessagesPrivateRead(messages []Message) bool {
	for _, message := range messages {
		if message.Role != "tool" {
			continue
		}
		if name, ok := toolResultStdoutName(message.Content); ok && PrivateReadTool(name) {
			return true
		}
	}
	return false
}

// toolResultStdoutName parses a stored result header; only a [stdout] body proves output.
func toolResultStdoutName(content string) (string, bool) {
	header, body, ok := strings.Cut(content, "\n")
	if !ok || !strings.HasPrefix(header, `<untrusted source="tool:`) || !strings.HasSuffix(header, `:output">`) {
		return "", false
	}
	name := strings.TrimSuffix(strings.TrimPrefix(header, `<untrusted source="tool:`), `:output">`)
	return name, name != "" && strings.HasPrefix(body, "[stdout]")
}

// ExposureToolFrom retains the first source only for the lifetime of this runner context.
func ExposureToolFrom(ctx context.Context) string {
	if state, ok := ctx.Value(provenanceKey{}).(*provenanceState); ok {
		if source := state.exposed.Load(); source != nil {
			return *source
		}
	}
	return ""
}

type exposureToolKey struct{}
type exposureTool struct {
	state *provenanceState
	name  string
}

// WithExposureTool attributes exposure inside a handler without leaking into child turns.
func WithExposureTool(ctx context.Context, name string) context.Context {
	state, _ := ctx.Value(provenanceKey{}).(*provenanceState)
	return context.WithValue(ctx, exposureToolKey{}, exposureTool{state: state, name: name})
}
