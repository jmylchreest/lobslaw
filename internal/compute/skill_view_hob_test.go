package compute_test

import (
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/tools"
)

type guideDocs struct{}

func (guideDocs) Has(name string) bool       { return name == "tidy-notes" }
func (guideDocs) Body(string) (string, bool) { return "Tidy the notes first.", true }
func (guideDocs) Reference(_, path string) (string, bool) {
	return "checklist text", path == "refs/checklist.md"
}

func TestHobReadsSelectedGuideAndNotAfterRemoval(t *testing.T) {
	t.Parallel()
	b := tools.NewBuiltins()
	if err := tools.RegisterSkillViewBuiltin(b, tools.SkillViewConfig{Docs: guideDocs{}}); err != nil {
		t.Fatal(err)
	}
	view, _ := b.Get("skill_view")
	agent, err := compute.NewAgent(compute.AgentConfig{Provider: compute.NewMockProvider()})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		tools []string
		read  bool
	}{
		{"selected with skill_view", []string{"skill_view", "tidy-notes"}, true},
		{"guide removed", []string{"skill_view"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := compute.ProcessMessageRequest{Bot: &compute.BotProfile{ID: "worker", Tools: tc.tools}}
			ctx := compute.WithSkillAccessForTest(t.Context(), agent, req)
			for _, args := range []map[string]string{{"name": "tidy-notes"}, {"name": "tidy-notes", "path": "refs/checklist.md"}} {
				out, _, err := view(ctx, args)
				if tc.read && (err != nil || !strings.Contains(string(out), "content")) {
					t.Fatalf("read %v refused: %v", args, err)
				}
				if !tc.read && (err == nil || !strings.Contains(err.Error(), "outside this actor's allowed set")) {
					t.Fatalf("read %v not refused: %v", args, err)
				}
			}
		})
	}
}
