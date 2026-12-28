package hearth

import (
	"encoding/base64"
	"testing"
)

func TestPostDeliveryStampsLocalOnlyVersion(t *testing.T) {
	s := chatJobService(t, Options{})

	// Local-only delivery should stamp the version
	id, err := s.PostDelivery(t.Context(), testOwner, "fern", "", "turn-1", "task-1", "Local report", "Secret findings", "report.md", base64.StdEncoding.EncodeToString([]byte("Secret findings")), true)
	if err != nil {
		t.Fatal(err)
	}

	var v Version
	err = s.edit(testOwner, func(w *workspace) error {
		d := w.Deliveries[id]
		if d == nil || d.Artifact == "" {
			t.Fatal("delivery has no artifact")
		}
		a := w.Artifacts[d.Artifact]
		if a == nil || len(a.Versions) == 0 {
			t.Fatal("artifact missing or has no versions")
		}
		v = a.Versions[0]
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !v.LocalOnly {
		t.Fatalf("local-only delivery version not stamped: %+v", v)
	}

	// Normal delivery should not stamp
	id2, err := s.PostDelivery(t.Context(), testOwner, "fern", "", "turn-2", "task-2", "Public report", "Shared findings", "report.md", base64.StdEncoding.EncodeToString([]byte("Shared findings")), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.edit(testOwner, func(w *workspace) error {
		d := w.Deliveries[id2]
		if d == nil || d.Artifact == "" {
			t.Fatal("delivery has no artifact")
		}
		a := w.Artifacts[d.Artifact]
		if a == nil || len(a.Versions) == 0 {
			t.Fatal("artifact missing or has no versions")
		}
		if a.Versions[0].LocalOnly {
			t.Fatal("non-local delivery version stamped local-only")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
