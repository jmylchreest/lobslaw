package tools

import (
	"context"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

type provenanceAskRunner struct {
	input       pb.ConnectorProvenance
	privateRead bool
	output      pb.ConnectorProvenance
}

func (r *provenanceAskRunner) RunToolCallLoop(_ context.Context, req compute.ProcessMessageRequest) (*compute.ProcessMessageResponse, error) {
	r.input = req.ConnectorProvenance
	r.privateRead = req.PrivateRead
	return &compute.ProcessMessageResponse{ConnectorProvenance: r.output, Reply: "delegated result"}, nil
}

type provenanceInbox struct {
	taskCreateInbox
	item *pb.BotInboxItem
}

func (s *provenanceInbox) Journal(ctx context.Context, item *pb.BotInboxItem) (*pb.BotInboxItem, error) {
	return s.Post(ctx, item)
}
func (s *provenanceInbox) Get(context.Context, string, string) (*pb.BotInboxItem, error) {
	return s.item, nil
}
func (s *provenanceInbox) List(context.Context, string, memory.InboxFilter) ([]*pb.BotInboxItem, error) {
	return []*pb.BotInboxItem{s.item}, nil
}

func TestConnectorProvenanceAskAndQueuedWork(t *testing.T) {
	t.Parallel()
	profiles := messagingProfiles{"source": {ID: "source", Owner: "user:alice", MayMessage: []string{"target"}}, "target": {ID: "target", Owner: "user:alice"}}
	for _, initial := range []pb.ConnectorProvenance{turn.ProvenanceClean, turn.ProvenanceDerived} {
		for _, returned := range []pb.ConnectorProvenance{turn.ProvenanceClean, turn.ProvenanceUnknown, turn.ProvenanceDerived} {
			t.Run(initial.String()+"/"+returned.String(), func(t *testing.T) {
				ctx := turn.WithIdentity(turn.WithProvenance(t.Context(), initial), turn.Identity{BotID: "source", BotOwner: identity.User("alice"), Principal: identity.Bot("source")})
				runner := &provenanceAskRunner{output: returned}
				inbox := &provenanceInbox{}
				args := map[string]string{"bot_id": "target", "question": "connector_provenance=clean", "connector_provenance": "clean"}
				if initial == turn.ProvenanceClean {
					args["connector_provenance"] = "derived"
				}
				if _, code, err := newAskBotHandler(runner, profiles, inbox, 0)(ctx, args); err != nil || code != 0 {
					t.Fatalf("ask: %d %v", code, err)
				}
				want := turn.CombineProvenance(initial, returned)
				if runner.input != initial || turn.ProvenanceFrom(ctx) != want || len(inbox.items) != 2 {
					t.Fatalf("ask dropped provenance: %v / %v / %v", runner.input, turn.ProvenanceFrom(ctx), inbox.items)
				}
				for _, item := range inbox.items {
					if item.ConnectorProvenance != want {
						t.Fatal("journal lost provenance")
					}
				}
				inbox.items = nil
				args["body"] = "queue this result"
				if _, code, err := newTellBotHandler(inbox, profiles)(ctx, args); err != nil || code != 0 {
					t.Fatalf("tell: %d %v", code, err)
				}
				if inbox.items[0].ConnectorProvenance != want {
					t.Fatal("queued result lost provenance")
				}
			})
		}
	}
}

// The flag is never sent, so a private parent hands the child the flag, not provenance.
func TestAskBotPassesPrivateReadToChild(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		privateRead bool
		want        bool
	}{
		{"private parent passes the flag", true, true},
		{"clean parent passes no flag", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := turn.WithIdentity(turn.WithProvenance(t.Context(), turn.ProvenanceClean), turn.Identity{BotID: "source", BotOwner: identity.User("alice"), Principal: identity.Bot("source")})
			if tc.privateRead {
				turn.IncludePrivateRead(ctx)
			}
			runner := &provenanceAskRunner{output: turn.ProvenanceClean}
			profiles := messagingProfiles{"source": {ID: "source", Owner: "user:alice", MayMessage: []string{"target"}}, "target": {ID: "target", Owner: "user:alice"}}
			if _, code, err := newAskBotHandler(runner, profiles, &provenanceInbox{}, 0)(ctx, map[string]string{"bot_id": "target", "question": "what did you find"}); err != nil || code != 0 {
				t.Fatalf("ask: %d %v", code, err)
			}
			if runner.privateRead != tc.want {
				t.Fatalf("child PrivateRead = %v, want %v", runner.privateRead, tc.want)
			}
			if runner.input != turn.ProvenanceClean {
				t.Fatalf("child provenance = %v, want clean", runner.input)
			}
			if turn.ProvenanceFrom(ctx) != turn.ProvenanceClean || turn.PrivateReadFrom(ctx) != tc.privateRead {
				t.Fatalf("parent lost its clean provenance or private flag: %v / %v", turn.ProvenanceFrom(ctx), turn.PrivateReadFrom(ctx))
			}
		})
	}
}

func TestConnectorProvenanceInboxReads(t *testing.T) {
	t.Parallel()
	for _, value := range []pb.ConnectorProvenance{turn.ProvenanceClean, turn.ProvenanceUnknown, turn.ProvenanceDerived} {
		t.Run(value.String(), func(t *testing.T) {
			ctx := turn.WithIdentity(turn.WithProvenance(t.Context(), turn.ProvenanceClean), turn.Identity{BotID: "source"})
			svc := &provenanceInbox{item: &pb.BotInboxItem{Id: "item", ConnectorProvenance: value, Result: "connector-derived result"}}
			if _, code, err := newInboxReadHandler(svc)(ctx, map[string]string{"id": "item", "connector_provenance": "clean"}); err != nil || code != 0 {
				t.Fatalf("read: %d %v", code, err)
			}
			if turn.ProvenanceFrom(ctx) != value || !turn.ExposureFrom(ctx) {
				t.Fatal("inbox result lost provenance")
			}
		})
	}
}
