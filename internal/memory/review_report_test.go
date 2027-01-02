package memory

import (
	"slices"
	"testing"
)

func TestReviewReportR1IdentityBindsResponsibilityKeyAndSortedPlan(t *testing.T) {
	key := testReviewKey()
	planned := []string{"slice-b", "slice-a"}
	id := ReviewReportTurnID("responsibility", key, planned)
	if got := ReviewReportTurnID("responsibility", key, []string{"slice-a", "slice-b"}); got != id {
		t.Fatal("plan ordering changed the delivery identity")
	}
	if !slices.Equal(planned, []string{"slice-b", "slice-a"}) {
		t.Fatal("identity mutated the caller's plan")
	}
	for _, change := range []func(*ReviewKey){
		func(k *ReviewKey) { k.Owner = "user:bob" },
		func(k *ReviewKey) { k.BotID = "other" },
		func(k *ReviewKey) { k.Repository = "acme/other" },
		func(k *ReviewKey) { k.PRNumber++ },
		func(k *ReviewKey) { k.HeadSHA = testReviewBase },
		func(k *ReviewKey) { k.BaseSHA = testReviewHead },
		func(k *ReviewKey) { k.ProfileVersion = "2.0.0" },
	} {
		other := key
		change(&other)
		if ReviewReportTurnID("responsibility", other, planned) == id {
			t.Fatal("distinct review reused a delivery identity")
		}
	}
	if ReviewReportTurnID("another-responsibility", key, planned) == id || ReviewReportTurnID("responsibility", key, []string{"slice-a"}) == id {
		t.Fatal("responsibility or plan was omitted from the identity")
	}
}
