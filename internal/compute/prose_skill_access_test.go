package compute

import (
	"context"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/promptgen"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestProseSkillNeedsNameInHobList(t *testing.T) {
	t.Parallel()
	index := []promptgen.SkillInfo{{Name: "tidy-notes"}, {Name: "other-guide"}}
	for _, tc := range []struct {
		name  string
		tools []string
		want  []string
	}{
		{"unrestricted", nil, []string{"tidy-notes", "other-guide"}},
		{"selected", []string{"skill_view", "tidy-notes"}, []string{"tidy-notes"}},
		{"unselected", []string{"skill_view"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &Agent{}
			req := ProcessMessageRequest{Bot: &BotProfile{ID: "worker", Tools: tc.tools}}
			var got []string
			for _, s := range a.visibleSkills(context.Background(), req, index) {
				got = append(got, s.Name)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("visible = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("visible = %v, want %v", got, tc.want)
				}
			}
			if tc.tools != nil && len(req.Bot.FilterTools([]Tool{{Name: "skill_view"}, {Name: "write_file"}})) > 1 {
				t.Fatal("selecting a skill added a tool")
			}
		})
	}
}

func TestCeilingGatesProseSkills(t *testing.T) {
	t.Parallel()
	index := []promptgen.SkillInfo{{Name: "tidy-notes"}}
	for _, tc := range []struct {
		name    string
		ceiling *pb.WorkRestrictions
		visible bool
	}{
		{"no ceiling", nil, true},
		{"ceiling names guide and skill_view", workCeiling("skill_view", "tidy-notes"), true},
		{"ceiling with skill_view only", workCeiling("skill_view"), false},
		{"ceiling with risk tier only", workCeiling("reversible"), false},
		{"two ceilings, one omits the guide", turn.CombineRestrictions(workCeiling("tidy-notes"), workCeiling("skill_view")), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &Agent{}
			ctx := turn.WithRestrictions(t.Context(), tc.ceiling)
			req := ProcessMessageRequest{Bot: &BotProfile{ID: "worker", Tools: []string{"skill_view", "tidy-notes"}}}
			if got := len(a.visibleSkills(ctx, req, index)) == 1; got != tc.visible {
				t.Fatalf("index visible = %v, want %v", got, tc.visible)
			}
			if got := a.withSkillAccess(ctx, req); SkillAccessAllowed(got, "tidy-notes") != tc.visible {
				t.Fatalf("direct read allowed = %v, want %v", !tc.visible, tc.visible)
			}
		})
	}
}
