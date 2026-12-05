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

// CombineProvenance preserves unknown origin and makes connector derivation irreversible.
func CombineProvenance(values ...pb.ConnectorProvenance) pb.ConnectorProvenance {
	out := ProvenanceClean
	for _, value := range values {
		if value == ProvenanceDerived {
			return ProvenanceDerived
		}
		if value != ProvenanceClean {
			out = ProvenanceUnknown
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
	value   atomic.Int32
	exposed atomic.Bool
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
		return state.exposed.Load()
	}
	return false
}

// IncludeExposure shares the provenance accumulator and can only make a turn stricter.
func IncludeExposure(ctx context.Context, exposed bool) {
	if exposed {
		if state, ok := ctx.Value(provenanceKey{}).(*provenanceState); ok {
			state.exposed.Store(true)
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
