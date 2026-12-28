package hearth

import (
	"context"
	"errors"
	"testing"
)

// TestPostDeliveryForwardsLocalOnlyToGate checks that the delivery path
// carries the local-only restriction into the job gate. The contract-18
// gate lives in the node wiring and refuses local-only jobs below contract
// 18, so without this propagation a delivery would slip past it.
func TestPostDeliveryForwardsLocalOnlyToGate(t *testing.T) {
	gate := errors.New("local-only jobs need data contract 18; finish the cluster upgrade first")
	var seen JobInput
	s := chatJobService(t, Options{Validate: func(_ context.Context, _ string, in JobInput) error {
		seen = in
		if in.LocalOnly {
			return gate
		}
		return nil
	}})
	if _, err := s.PostDelivery(t.Context(), testOwner, "fern", "", "turn-local", "task-local", "Private note", "Confidential finding", "", "", true); !errors.Is(err, gate) {
		t.Fatalf("local-only delivery did not reach the gate: %v", err)
	}
	if !seen.LocalOnly || seen.Title != "Private note" || seen.Bot != "fern" {
		t.Fatalf("gate input lost the delivery fields: %+v", seen)
	}
	if err := s.edit(testOwner, func(w *workspace) error {
		if len(w.Deliveries) != 0 {
			t.Fatalf("refused delivery was stored anyway: %v", w.Deliveries)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PostDelivery(t.Context(), testOwner, "fern", "", "turn-plain", "task-plain", "Public note", "Open finding", "", "", false); err != nil {
		t.Fatalf("plain delivery rejected by the gate: %v", err)
	}
}
