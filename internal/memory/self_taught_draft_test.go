package memory

import (
	"testing"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestExplicitSkillDraftStaysInactiveInAutoMode(t *testing.T) {
	s := selfTaught(t, SelfLearningAuto)
	rec, err := s.Propose(t.Context(), &pb.SelfTaughtRecord{Name: "workshop-review", Body: "Review the current notes.", Owner: "user:alice", Kind: pb.SelfTaughtKind_SELF_TAUGHT_KIND_SKILL}, ProposeIntent{RequireReview: true})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.Get(rec.Id)
	if err != nil || saved.GetState() != pb.SelfTaughtState_SELF_TAUGHT_STATE_PROPOSED {
		t.Fatalf("draft was not saved for review: %v, %v", saved, err)
	}
}
