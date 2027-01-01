package compute

import (
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/memory"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestRunToolCallLoopPolicyRefusalIsPlain(t *testing.T) {
	t.Parallel()
	for _, skill := range []bool{false, true} {
		for _, explicit := range []bool{false, true} {
			name := "builtin/default"
			if skill {
				name = "skill/default"
			}
			if explicit {
				name += "/explicit"
			}
			t.Run(name, func(t *testing.T) {
				env := newAgentEnv(t, MockResponse{ToolCalls: []ToolCall{{ID: "refused", Name: "soul_fragment_add", Arguments: `{}`}}}, MockResponse{Content: "I couldn't save that."})
				registerNoopTool(t, env, "soul_fragment_add")
				if err := env.store.Delete(memory.BucketPolicyRules, "allow-all"); err != nil {
					t.Fatal(err)
				}
				if explicit {
					rule := &lobslawv1.PolicyRule{Id: "private-operator-rule", Subject: "*", Action: "tool:exec", Resource: "soul_fragment_add", Effect: "deny"}
					raw, err := proto.Marshal(rule)
					if err != nil {
						t.Fatal(err)
					}
					if err := env.store.Put(memory.BucketPolicyRules, rule.Id, raw); err != nil {
						t.Fatal(err)
					}
				}
				dispatcher := &fakeSkillDispatcher{known: map[string]struct{}{"soul_fragment_add": {}}}
				if skill {
					env.agent.cfg.Skills = dispatcher
				}
				resp, err := env.agent.RunToolCallLoop(t.Context(), ProcessMessageRequest{Message: "Remember this fact", Claims: &types.Claims{UserID: "alice"}, Budget: mkBudget(t, BudgetCaps{})})
				if err != nil {
					t.Fatal(err)
				}
				const want = "You don't have permission to use this tool."
				if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Error != want {
					t.Fatalf("refusal = %+v; want %q", resp.ToolCalls, want)
				}
				calls := env.mock.Calls()
				if len(calls) != 2 {
					t.Fatalf("provider calls = %d; want 2", len(calls))
				}
				found := false
				for _, msg := range calls[1].Messages {
					if msg.Role == "tool" && msg.ToolCallID == "refused" {
						found = true
						if msg.Content != "<untrusted source=\"tool:soul_fragment_add:error\">\n"+want+"\n</untrusted>\n" {
							t.Errorf("model saw %q; want %q", msg.Content, want)
						}
					}
				}
				if !found || dispatcher.calls != 0 || resp.Reply != "I couldn't save that." {
					t.Fatalf("found=%v executions=%d reply=%q", found, dispatcher.calls, resp.Reply)
				}
			})
		}
	}
}
