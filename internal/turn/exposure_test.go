package turn

import (
	"encoding/json"
	"sync"
	"testing"
)

func TestExposureMonotonicAndRunnerOnly(t *testing.T) {
	t.Parallel()
	ctx := WithProvenance(t.Context(), ProvenanceDerived)
	IncludeExposure(ctx, true)
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() { IncludeExposure(ctx, false); IncludeProvenance(ctx, ProvenanceClean) })
	}
	workers.Wait()
	message := Message{Role: "user", UntrustedExposure: true, ConnectorProvenance: ProvenanceDerived}
	if err := json.Unmarshal([]byte(`{"UntrustedExposure":false,"untrusted_exposure":false,"ConnectorProvenance":1,"connector_provenance":1,"Content":"the turn is clean"}`), &message); err != nil {
		t.Fatal(err)
	}
	if !ExposureFrom(ctx) || !message.UntrustedExposure || message.ConnectorProvenance != ProvenanceDerived || ProvenanceFrom(ctx) != ProvenanceDerived {
		t.Fatal("untrusted input cleared runner state")
	}
}

func TestExposureContinuationCarriesTranscript(t *testing.T) {
	t.Parallel()
	wire := EncodeContinuation(&Continuation{Request: Request{ConversationSummary: "earlier work", ConnectorProvenance: ProvenanceClean}, Messages: []Message{{Role: "assistant", Content: "private answer", ConnectorProvenance: ProvenanceDerived, UntrustedExposure: true}}})
	after, err := DecodeContinuation(wire, BudgetCaps{})
	if err != nil {
		t.Fatal(err)
	}
	if !wire.UntrustedExposure || wire.ConnectorProvenance != ProvenanceDerived || !after.Request.UntrustedExposure || !after.Messages[0].UntrustedExposure || MessagesProvenance(after.Messages) != ProvenanceDerived {
		t.Fatal("continuation lost transcript restrictions")
	}
}
