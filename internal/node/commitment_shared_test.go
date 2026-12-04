package node

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/google/calendar"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/tools"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestCommitmentTurnPreservesSharedRestriction(t *testing.T) {
	for _, shared := range []bool{true, false} {
		for _, prefix := range []string{memory.CommitmentTurnPrefix, memory.WatchTurnPrefix} {
			for _, resume := range []bool{false, true} {
				t.Run(fmt.Sprintf("shared=%v/prefix=%s/resume=%v", shared, prefix, resume), func(t *testing.T) {
					n, executor, requests := newHobGitHubFixture(t)
					calls := []compute.ToolCall{{ID: "github", Name: "github_pull_requests", Arguments: `{"owner":"acme","repo":"repo"}`}}
					if shared {
						if err := tools.RegisterCalendarBuiltins(n.builtinsRegistry, &calendar.Service{}); err != nil {
							t.Fatal(err)
						}
						for _, def := range tools.CalendarToolDefs() {
							if err := n.toolRegistry.Register(def); err != nil {
								t.Fatal(err)
							}
						}
						n.policyEngine.SetDefaults([]types.PolicyRule{{ID: "read", Subject: "*", Action: "tool:exec", Resource: "*", Effect: types.EffectAllow}})
						calls = append(calls, compute.ToolCall{ID: "calendar", Name: "calendar_list", Arguments: `{"connection":"alice"}`})
					}
					provider := compute.NewMockProvider(compute.MockResponse{ToolCalls: calls}, compute.MockResponse{Content: "done"})
					a, err := compute.NewAgent(compute.AgentConfig{Provider: provider, Registry: n.toolRegistry, Executor: executor})
					if err != nil {
						t.Fatal(err)
					}
					params := map[string]string{"channel": "telegram", "chat_id": "42"}
					if shared {
						params["shared"] = "true"
					}
					req, err := n.commitmentTurnRequest(&pb.AgentCommitment{Id: "check", Owner: "user:alice", Params: params}, "check", prefix)
					if err != nil {
						t.Fatal(err)
					}
					if req.SharedConversation != shared || a.TurnIdentityFor(req).Shared != shared {
						t.Fatal("commitment lost its conversation restriction")
					}
					var resp *compute.ProcessMessageResponse
					if resume {
						resp, err = a.ResumeFromConfirmation(t.Context(), req, []compute.Message{{Role: "user", Content: "check"}})
					} else {
						resp, err = a.RunToolCallLoop(t.Context(), req)
					}
					if err != nil || len(resp.ToolCalls) != len(calls) {
						t.Fatalf("commitment turn: %+v %v", resp, err)
					}
					for _, invocation := range resp.ToolCalls {
						if shared && (invocation.ExitCode == 0 || !strings.Contains(invocation.Output, "private conversation required")) {
							t.Errorf("%s escaped shared restriction: %+v", invocation.ToolName, invocation)
						}
						if !shared && (invocation.Error != "" || invocation.ExitCode != 0 || !strings.Contains(invocation.Output, "Owner's PR")) {
							t.Errorf("private commitment refused: %+v", invocation)
						}
					}
					if (requests.Load() == 0) != shared {
						t.Fatalf("shared=%v: GitHub received %d requests", shared, requests.Load())
					}
				})
			}
		}
	}
}
