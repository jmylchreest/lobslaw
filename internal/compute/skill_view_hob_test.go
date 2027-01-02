package compute_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/github/readiness"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

type guideDocs struct{}

func (guideDocs) Has(name string) bool       { return name == "tidy-notes" }
func (guideDocs) Body(string) (string, bool) { return "Tidy the notes first.", true }
func (guideDocs) Reference(_, path string) (string, bool) {
	return "checklist text", path == "refs/checklist.md"
}

type pinnedGuideDocs struct {
	guideDocs
	version string
}

func (d pinnedGuideDocs) ReadVersion(name, version, path string) (string, bool, error) {
	if d.version != version {
		return "", false, fmt.Errorf("pinned profile skill %q version %q is unavailable", name, version)
	}
	if path == "" {
		text, ok := d.Body(name)
		return text, ok, nil
	}
	text, ok := d.Reference(name, path)
	return text, ok, nil
}

func TestNativeReviewSkillViewUsesPinnedVersion(t *testing.T) {
	t.Parallel()
	plans, err := readiness.PlanSlices(readiness.PlanInput{Key: memory.ReviewKey{Owner: "user:alice", BotID: "reviewer",
		Repository: "acme/app", PRNumber: 1, HeadSHA: strings.Repeat("a", 40), BaseSHA: strings.Repeat("b", 40),
		ProfileSkill: "tidy-notes", ProfileVersion: "1.0.1"}})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := plans[0].Marshal()
	if err != nil {
		t.Fatal(err)
	}
	agent, err := compute.NewAgent(compute.AgentConfig{Provider: compute.NewMockProvider()})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		docs    tools.SkillDoc
		sender  string
		wantErr string
	}{
		{"pinned version", pinnedGuideDocs{version: "1.0.1"}, "operator", ""},
		{"updated version", pinnedGuideDocs{version: "1.0.2"}, "operator", `version "1.0.1" is unavailable`},
		{"version cannot be checked", guideDocs{}, "operator", `version "1.0.1" cannot be verified`},
		{"untrusted sender", pinnedGuideDocs{version: "1.0.1"}, "bot:other", "outside this actor's allowed set"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			builtins := tools.NewBuiltins()
			if err := tools.RegisterSkillViewBuiltin(builtins, tools.SkillViewConfig{Docs: tc.docs}); err != nil {
				t.Fatal(err)
			}
			view, _ := builtins.Get("skill_view")
			ctx := compute.WithTaskExecution(t.Context(), turn.TaskScope{ID: "task"}, nil)
			ctx = compute.WithReviewInbox(ctx, &pb.BotInboxItem{TaskId: "task", Sender: tc.sender, Recipient: "reviewer", RequestedBy: "user:alice",
				Kind: pb.InboxKind_INBOX_KIND_TASK, CorrelationId: memory.ReviewInboxPlanPrefix + string(encoded)},
				&pb.TaskApprovalRecord{Id: "task", Owner: "user:alice", Actor: "bot:reviewer", TurnId: "review-turn"})
			ctx = turn.WithRestrictions(ctx, memory.ShadowReviewRestrictions())
			ctx = compute.WithSkillAccessForTest(ctx, agent, compute.ProcessMessageRequest{BotID: "reviewer", TurnID: "review-turn",
				Bot: &compute.BotProfile{Tools: []string{"skill_view"}}})
			for _, path := range []string{"", "refs/checklist.md"} {
				out, code, err := view(ctx, map[string]string{"name": "tidy-notes", "path": path})
				if tc.wantErr == "" {
					if err != nil || code != 0 || !strings.Contains(string(out), "content") {
						t.Fatalf("pinned read refused: %s, %d, %v", out, code, err)
					}
				} else if err == nil || code != 2 || len(out) != 0 || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("wanted %q, got %s, %d, %v", tc.wantErr, out, code, err)
				}
			}
			if out, _, err := view(ctx, map[string]string{"name": "other"}); err == nil || len(out) != 0 || !strings.Contains(err.Error(), "outside this actor's allowed set") {
				t.Fatalf("final handler allowed another name: %s, %v", out, err)
			}
		})
	}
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
