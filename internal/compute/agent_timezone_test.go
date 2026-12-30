package compute

import (
	"context"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestToolIdentityReceivesTimezoneOnFreshAndResumedTurns(t *testing.T) {
	t.Parallel()
	for _, resumed := range []bool{false, true} {
		for _, explicit := range []string{"", "America/New_York"} {
			t.Run(explicit+map[bool]string{false: "fresh", true: "resumed"}[resumed], func(t *testing.T) {
				t.Parallel()
				env := newAgentEnv(t, MockResponse{ToolCalls: []ToolCall{{ID: "zone", Name: "zone_probe", Arguments: `{}`}}}, MockResponse{Content: "Done"})
				env.agent.cfg.TimezoneResolver = func(user string) string {
					if user != "alice" {
						t.Errorf("resolved %s", user)
					}
					return "Europe/London"
				}
				dispatcher := newTestDispatcher()
				seen := ""
				if err := dispatcher.Register("zone_probe", func(ctx context.Context, _ map[string]string) ([]byte, int, error) {
					id, _ := turn.IdentityFrom(ctx)
					seen = id.Timezone
					return []byte("ok"), 0, nil
				}); err != nil {
					t.Fatal(err)
				}
				env.executor.SetBuiltins(dispatcher)
				if err := env.reg.Register(&types.ToolDef{Name: "zone_probe", Path: BuiltinScheme + "zone_probe", RiskTier: types.RiskReversible}); err != nil {
					t.Fatal(err)
				}
				req := ProcessMessageRequest{Claims: &types.Claims{UserID: "alice"}, UserTimezone: explicit, Budget: mkBudget(t, BudgetCaps{}), Message: "What time?"}
				var err error
				if resumed {
					_, err = env.agent.ResumeFromConfirmation(t.Context(), req, []Message{{Role: "user", Content: "What time?"}})
				} else {
					_, err = env.agent.RunToolCallLoop(t.Context(), req)
				}
				if err != nil {
					t.Fatal(err)
				}
				want := explicit
				if want == "" {
					want = "Europe/London"
				}
				if seen != want {
					t.Fatalf("tool time zone = %q, want %q", seen, want)
				}
			})
		}
	}
}
