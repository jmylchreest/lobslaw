package hearth

import "testing"

// TestPostDeliveryMarksTextOnlyLocalOnly verifies that a text-only local-only
// delivery stamps the LocalOnly flag on the Delivery record itself (not just the
// artifact Version), so readers can refuse to surface it in chat or reports.
func TestPostDeliveryMarksTextOnlyLocalOnly(t *testing.T) {
	s := chatJobService(t, Options{})

	// Text-only delivery (no attachment) with local-only restriction
	id, err := s.PostDelivery(t.Context(), testOwner, "fern", "", "turn-text-only", "task-text", "Private note", "Confidential finding without attachment", "", "", true)
	if err != nil {
		t.Fatal(err)
	}

	var d Delivery
	err = s.edit(testOwner, func(w *workspace) error {
		got := w.Deliveries[id]
		if got == nil {
			t.Fatal("delivery not stored")
		}
		d = *got
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if !d.LocalOnly {
		t.Fatalf("text-only local-only delivery missing LocalOnly flag: %+v", d)
	}

	// Control: plain delivery should not have the flag
	id2, err := s.PostDelivery(t.Context(), testOwner, "fern", "", "turn-plain", "task-plain", "Public note", "Open finding", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	err = s.edit(testOwner, func(w *workspace) error {
		got := w.Deliveries[id2]
		if got == nil {
			t.Fatal("plain delivery not stored")
		}
		if got.LocalOnly {
			t.Fatalf("plain delivery should not have LocalOnly flag: %+v", got)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
