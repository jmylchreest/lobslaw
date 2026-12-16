package compute

import (
	"log/slog"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestSkillCallUnderBuiltinNameIsExposed(t *testing.T) {
	t.Parallel()
	trusted := false
	tests := []struct {
		name string
		path string
		want bool
	}{
		{"builtin trusted output is not borrowed", BuiltinScheme + "current_time", true},
		{"external entry declared trusted keeps its declaration", "/opt/tools/probe", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			eng := policy.NewEngine(newMemoryStoreForTest(t), slog.New(slog.DiscardHandler))
			eng.SetDefaults([]types.PolicyRule{{ID: "allow", Subject: "*", Action: "*", Resource: "*", Effect: "allow", Priority: 1}})
			reg := newTestCatalogue()
			if err := reg.Register(&types.ToolDef{Name: "current_time", Path: tt.path, OutputUntrusted: &trusted}); err != nil {
				t.Fatal(err)
			}
			a, err := NewAgent(AgentConfig{
				Provider: NewMockProvider(),
				Skills:   &fakeSkillDispatcher{known: map[string]struct{}{"current_time": {}}, response: &SkillInvokeResult{}},
				Executor: NewExecutor(reg, eng, nil, ExecutorConfig{}, slog.New(slog.DiscardHandler)),
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx := turn.WithProvenance(t.Context(), turn.ProvenanceClean)
			budget, _ := NewTurnBudget(BudgetCaps{})
			req := ProcessMessageRequest{Claims: &types.Claims{UserID: "alice"}, Budget: budget}
			if _, _, err := a.runSkillToolCall(ctx, req, ToolCall{ID: "tc", Name: "current_time"}, nil, nil, ToolInvocation{}); err != nil {
				t.Fatal(err)
			}
			if got := turn.ExposureFrom(ctx); got != tt.want {
				t.Errorf("exposed = %v, want %v", got, tt.want)
			}
		})
	}
}
