package hearth

import (
	"encoding/base64"
	"testing"
)

func TestReviewReportR1RetainedArtifactPreventsRedelivery(t *testing.T) {
	s := chatJobService(t, Options{})
	const turnID = "review-report-identity"
	id, err := s.PostDelivery(t.Context(), testOwner, "fern", "", turnID, "", "Review report", "See attachment.", "review.md", base64.StdEncoding.EncodeToString([]byte("Findings")), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.edit(testOwner, func(w *workspace) error { delete(w.Deliveries, id); return nil }); err != nil {
		t.Fatal(err)
	}
	if exists, err := s.HasDelivery(t.Context(), testOwner, "fern", turnID); err != nil || !exists {
		t.Fatalf("identity lost on delivery pruning: %v, %v", exists, err)
	}
	if exists, err := s.HasDelivery(t.Context(), "user:someone-else", "fern", turnID); err != nil || exists {
		t.Fatalf("identity visible to another owner: %v, %v", exists, err)
	}
	if _, err := s.PostDelivery(t.Context(), testOwner, "fern", "", turnID, "", "Review report", "See attachment.", "review.md", base64.StdEncoding.EncodeToString([]byte("Findings")), false); err != nil {
		t.Fatal(err)
	}
	snap := s.snapshot(testOwner)
	if len(snap.Deliveries) != 0 || len(snap.Artifacts) != 1 || len(snap.Artifacts[0].Versions) != 1 {
		t.Fatal("pruned delivery was recreated")
	}
}
