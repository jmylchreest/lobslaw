package readiness

import (
	"slices"
	"testing"
)

func TestEveryHoldHasAnExplicitClass(t *testing.T) {
	for _, h := range Holds() {
		c := ClassOfHold(string(h))
		if _, ok := ParseClass(string(c)); !ok || c == ClassEligible {
			t.Errorf("hold %q maps to %q", h, c)
		}
		if c == ClassEvidence && h != HoldUnknownEvidence && h != HoldTruncated && h != HoldStaleSnapshot {
			t.Errorf("hold %q fell through to the evidence class", h)
		}
	}
}

func TestClassesOf(t *testing.T) {
	tests := []struct {
		name     string
		eligible bool
		holds    []string
		want     []Class
	}{
		{"eligible", true, nil, []Class{ClassEligible}},
		{"one hold", false, []string{"quiet_period"}, []Class{ClassQuiet}},
		{"grouped holds collapse", false, []string{"checks_failing", "checks_pending"}, []Class{ClassChecks}},
		{"canonical order", false, []string{"unknown_evidence", "draft", "own_author"}, []Class{ClassDraft, ClassOwn, ClassEvidence}},
		{"unknown reason fails closed", false, []string{"invented"}, []Class{ClassEvidence}},
		{"unexplained ineligible fails closed", false, nil, []Class{ClassEvidence}},
		{"eligible with holds is not eligible", true, []string{"draft"}, []Class{ClassDraft}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassesOf(tc.eligible, tc.holds); !slices.Equal(got, tc.want) {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}
