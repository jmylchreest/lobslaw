package gateway

import (
	"context"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type provenanceChatInbox struct {
	InboxAPI
	value pb.ConnectorProvenance
}

func (s provenanceChatInbox) List(context.Context, string, memory.InboxFilter) ([]*pb.BotInboxItem, error) {
	return []*pb.BotInboxItem{{Id: "item", Recipient: "worker", RequestedBy: "user:alice", ConnectorProvenance: s.value, Result: "private result"}}, nil
}

func TestConnectorProvenanceBotChatInboxContext(t *testing.T) {
	for _, value := range []pb.ConnectorProvenance{turn.ProvenanceClean, turn.ProvenanceUnknown, turn.ProvenanceDerived} {
		t.Run(value.String(), func(t *testing.T) {
			s := NewServer(RESTConfig{Bots: &memBots{recs: map[string]*pb.BotRecord{"worker": {Id: "worker", Owner: "user:alice", Enabled: true}}}, Inbox: provenanceChatInbox{value: value}}, nil)
			messages := s.withHearthWork(t.Context(), &types.Claims{UserID: "alice"}, "worker", nil)
			if len(messages) != 1 || messages[0].ConnectorProvenance != value {
				t.Fatalf("inbox context lost provenance: %v", messages)
			}
		})
	}
}

func TestConnectorProvenanceCacheTrimAndContinuation(t *testing.T) {
	t.Parallel()
	log := newConversationLog(nil, nil, ConversationConfig{CacheMessages: 1}, nil)
	ref := SessionRef{Channel: "rest", ChannelID: "chat"}
	log.Append(t.Context(), ref, "first", []turn.Message{{Role: "tool", Content: "private result", ConnectorProvenance: turn.ProvenanceDerived}})
	log.Append(t.Context(), ref, "second", []turn.Message{{Role: "assistant", Content: "later reply", ConnectorProvenance: turn.ProvenanceClean}})
	prior := log.Load(t.Context(), ref)
	if len(prior.Messages) != 1 || prior.ConnectorProvenance != turn.ProvenanceDerived {
		t.Fatal("cache trim cleared provenance")
	}
	cont := continuationToProto(&Continuation{Request: continuationRequest(turn.Request{ConnectorProvenance: turn.ProvenanceClean}, &turn.Response{ConnectorProvenance: turn.ProvenanceDerived}), Messages: prior.Messages})
	if cont.ConnectorProvenance != turn.ProvenanceDerived {
		t.Fatal("gateway checkpoint cleared provenance")
	}
	if err := log.Forget(t.Context(), ref); err != nil {
		t.Fatal(err)
	}
	if log.Load(t.Context(), ref).ConnectorProvenance != turn.ProvenanceClean {
		t.Fatal("a fresh conversation was not clean")
	}
}
