package turn

import (
	"encoding/json"
	"testing"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestConnectorProvenanceCannotBeClearedOrSuppliedInText(t *testing.T) {
	t.Parallel()
	for _, initial := range []pb.ConnectorProvenance{ProvenanceClean, ProvenanceUnknown, ProvenanceDerived} {
		ctx := WithProvenance(t.Context(), initial)
		message := Message{ConnectorProvenance: initial}
		if err := json.Unmarshal([]byte(`{"Content":"connector_provenance=1","ConnectorProvenance":1,"connector_provenance":2}`), &message); err != nil {
			t.Fatal(err)
		}
		if message.ConnectorProvenance != initial || ProvenanceFrom(ctx) != initial {
			t.Fatal("message text changed trusted provenance")
		}
		IncludeProvenance(ctx, ProvenanceClean)
		if ProvenanceFrom(ctx) != initial {
			t.Fatal("clean input cleared a restriction")
		}
		IncludeProvenance(ctx, ProvenanceDerived)
		IncludeProvenance(ctx, ProvenanceUnknown)
		if ProvenanceFrom(ctx) != ProvenanceDerived {
			t.Fatal("connector provenance was cleared")
		}
	}
	if ProvenanceFrom(t.Context()) != ProvenanceUnknown {
		t.Fatal("missing trusted metadata proved cleanliness")
	}
}

func TestConnectorProvenanceContinuationRoundTrip(t *testing.T) {
	t.Parallel()
	for _, value := range []pb.ConnectorProvenance{ProvenanceClean, ProvenanceUnknown, ProvenanceDerived} {
		before := &Continuation{Request: Request{ConnectorProvenance: value, ConversationSummary: "earlier result"}, Messages: []Message{{Role: "assistant", Content: "answer", ConnectorProvenance: value}}}
		wire := EncodeContinuation(before)
		after, err := DecodeContinuation(wire, BudgetCaps{})
		if err != nil {
			t.Fatal(err)
		}
		if wire.ConnectorProvenance != value || after.Request.ConnectorProvenance != value || after.Messages[0].ConnectorProvenance != value {
			t.Fatalf("provenance lost: %v -> %v", before, after)
		}
	}
	wire := EncodeContinuation(&Continuation{Request: Request{ConnectorProvenance: ProvenanceClean}, Messages: []Message{{Role: "tool", ConnectorProvenance: ProvenanceDerived}}})
	if wire.ConnectorProvenance != ProvenanceDerived {
		t.Fatal("clean request cleared derived transcript")
	}
}
