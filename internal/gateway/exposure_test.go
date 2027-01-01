package gateway

import (
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
)

func TestExposureCacheTrimAndContinuation(t *testing.T) {
	t.Parallel()
	log := newConversationLog(nil, nil, ConversationConfig{CacheMessages: 1}, nil)
	ref := SessionRef{Channel: "rest", ChannelID: "exposure"}
	log.Append(t.Context(), ref, "first", []turn.Message{{Role: "tool", Content: "private result", ConnectorProvenance: turn.ProvenanceDerived, UntrustedExposure: true}})
	log.Append(t.Context(), ref, "later", []turn.Message{{Role: "assistant", Content: "later reply", ConnectorProvenance: turn.ProvenanceClean}})
	prior := log.Load(t.Context(), ref)
	if !prior.UntrustedExposure || !turn.MessagesExposure(prior.Messages) || prior.ConnectorProvenance != turn.ProvenanceDerived {
		t.Fatal("cache trim lost trust markers")
	}
	cont := continuationToProto(&Continuation{Request: continuationRequest(turn.Request{}, &turn.Response{UntrustedExposure: true, ConnectorProvenance: turn.ProvenanceDerived}), Messages: prior.Messages})
	if !cont.UntrustedExposure || cont.ConnectorProvenance != turn.ProvenanceDerived {
		t.Fatal("gateway checkpoint lost trust markers")
	}
}
