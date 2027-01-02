package compute

import (
	"context"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/promptgen"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestReviewProfileReadAccess(t *testing.T) {
	t.Parallel()
	f := newReviewContinuationFixture(t, 1)
	index := []promptgen.SkillInfo{{Name: "review", Version: "1"}, {Name: "other", Version: "1"}}
	taskContext := func(ctx context.Context, id string) context.Context {
		return WithTaskExecution(ctx, turn.TaskScope{ID: id, Owner: "user:alice", Actor: "bot:reviewer", ClaimToken: "claim"},
			func(context.Context, *pb.CheckGrantTaskApprovalRequest) (*pb.CheckGrantTaskApprovalResponse, error) {
				return &pb.CheckGrantTaskApprovalResponse{}, nil
			})
	}
	for _, tc := range []struct {
		name    string
		ctx     context.Context
		turnID  string
		owned   bool
		canRead bool
	}{
		{"native review", f.ctx(t), "review-turn", true, true},
		{"ceiling still gates execution", f.ctx(t), "review-turn", true, true},
		{"ordinary task", taskContext(t.Context(), "task"), "review-turn", true, false},
		{"another turn", f.ctx(t), "another-turn", true, false},
		{"another task", taskContext(f.ctx(t), "child"), "review-turn", true, false},
		{"ownership denied", f.ctx(t), "review-turn", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			skills := &fakeSkillDispatcher{known: map[string]struct{}{"review": {}, "other": {}}}
			a := &Agent{cfg: AgentConfig{Skills: skills, SkillAllowed: func(context.Context, string) bool { return tc.owned },
				Soul: func() *types.SoulConfig { return &types.SoulConfig{} }, SkillsProvider: func() []promptgen.SkillInfo { return index }}}
			req := ProcessMessageRequest{BotID: "reviewer", TurnID: tc.turnID, Budget: mkBudget(t, BudgetCaps{}),
				Bot: &BotProfile{ID: "reviewer", Tools: []string{"skill_view"}}}
			if tc.name == "ceiling still gates execution" {
				req.Bot.Tools = append(req.Bot.Tools, "review")
			}
			ctx := turn.WithRestrictions(tc.ctx, memory.ShadowReviewRestrictions())
			ctx = a.withSkillAccess(ctx, req)
			visible := a.visibleSkills(ctx, req, index)
			if tc.canRead {
				if len(visible) != 1 || visible[0].Name != "review" || visible[0].Version != "1" {
					t.Fatalf("profile index = %+v", visible)
				}
			} else if len(visible) != 0 {
				t.Fatalf("unexpected index entries: %+v", visible)
			}
			if err := a.fillDefaults(ctx, &req); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(req.SystemPrompt, "**review**") != tc.canRead || strings.Contains(req.SystemPrompt, "**other**") {
				t.Fatalf("model's skills index does not match read access: %s", req.SystemPrompt)
			}
			if got := SkillAccessAllowed(ctx, "review"); got != tc.canRead {
				t.Fatalf("profile read = %v, want %v", got, tc.canRead)
			}
			if SkillAccessAllowed(ctx, "other") || a.skillAllowed(ctx, req, "review") {
				t.Fatal("profile read permission widened other access or execution")
			}
			if tc.name == "ownership denied" {
				inv, _, err := a.runToolCall(ctx, req, ToolCall{Name: "skill_view", Arguments: `{"name":"review"}`})
				if err != nil || !strings.Contains(inv.Error, `pinned profile skill "review" version "1" is unavailable`) {
					t.Fatalf("missing or inaccessible pin was not identified: %+v, %v", inv, err)
				}
			}
			inv, _, err := a.runToolCall(ctx, req, ToolCall{Name: "review", Arguments: `{}`})
			if err != nil || inv.Error == "" || skills.calls != 0 {
				t.Fatalf("profile executed: %+v, %v, calls=%d", inv, err, skills.calls)
			}
		})
	}
}

func TestReviewProfileIndexRejectsAnotherVersion(t *testing.T) {
	t.Parallel()
	f := newReviewContinuationFixture(t, 1)
	a := &Agent{}
	req := ProcessMessageRequest{BotID: "reviewer", TurnID: "review-turn", Bot: &BotProfile{Tools: []string{"skill_view"}}}
	ctx := turn.WithRestrictions(f.ctx(t), memory.ShadowReviewRestrictions())
	if got := a.visibleSkills(ctx, req, []promptgen.SkillInfo{{Name: "review", Version: "2"}}); len(got) != 0 {
		t.Fatalf("advertised another version: %+v", got)
	}
}

func TestReviewProfileSkillViewDispatch(t *testing.T) {
	t.Parallel()
	f := newReviewContinuationFixture(t, 1)
	dispatcher := newTestDispatcher()
	calls := 0
	if err := dispatcher.Register("skill_view", func(ctx context.Context, args map[string]string) ([]byte, int, error) {
		calls++
		if !SkillAccessAllowed(ctx, args["name"]) || SkillReadVersion(ctx, args["name"]) != "1" {
			t.Fatal("final handler lost the pinned read grant")
		}
		return []byte("profile checklist"), 0, nil
	}); err != nil {
		t.Fatal(err)
	}
	env := newTestEnv(t)
	env.executor.SetBuiltins(dispatcher)
	if err := env.reg.Register(&types.ToolDef{Name: "skill_view", Path: BuiltinScheme + "skill_view", RiskTier: types.RiskReversible}); err != nil {
		t.Fatal(err)
	}
	a := &Agent{cfg: AgentConfig{Executor: env.executor}}
	req := ProcessMessageRequest{BotID: "reviewer", TurnID: "review-turn", Claims: &types.Claims{UserID: "alice", Scope: "*"},
		Bot: &BotProfile{Tools: []string{"skill_view"}}, Budget: mkBudget(t, BudgetCaps{})}
	ctx := a.withSkillAccess(turn.WithRestrictions(f.ctx(t), memory.ShadowReviewRestrictions()), req)
	inv, _, err := a.runToolCall(ctx, req, ToolCall{Name: "skill_view", Arguments: `{"name":"review"}`})
	if err != nil || inv.Error != "" || !strings.Contains(inv.Output, "profile checklist") || calls != 1 {
		t.Fatalf("profile read failed: %+v, %v, calls=%d", inv, err, calls)
	}
	inv, _, err = a.runToolCall(ctx, req, ToolCall{Name: "skill_view", Arguments: `{"name":"other"}`})
	if err != nil || !strings.Contains(inv.Error, "outside this actor's allowed set") || calls != 1 {
		t.Fatalf("unrelated skill reached the handler: %+v, %v, calls=%d", inv, err, calls)
	}
}
