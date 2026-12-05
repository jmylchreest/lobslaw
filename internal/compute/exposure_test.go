package compute

import (
	"context"
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func exposureEnvironment(t *testing.T, replies ...MockResponse) (*agentEnv, map[string]int) {
	t.Helper()
	env := newAgentEnv(t, replies...)
	calls := map[string]int{}
	dispatcher := newTestDispatcher()
	for _, def := range []struct {
		name      string
		risk      types.RiskTier
		untrusted bool
	}{
		{"calendar_events", types.RiskReversible, false},
		{"github_issue_read", types.RiskCommunicating, true},
		{"fetch_url", types.RiskCommunicating, true},
		{"web_search", types.RiskCommunicating, true},
		{"notify", types.RiskCommunicating, false},
		{"slack_post", types.RiskCommunicating, false},
		{"delete", types.RiskIrreversible, false},
		{"read", types.RiskReversible, false},
	} {
		tool := &types.ToolDef{Name: def.name, Path: BuiltinScheme + def.name, RiskTier: def.risk, OutputUntrusted: new(def.untrusted)}
		if strings.HasPrefix(def.name, "github_") {
			tool.Effects = &types.ToolEffects{State: types.ToolReads}
		}
		if err := env.reg.Register(tool); err != nil {
			t.Fatal(err)
		}
		if err := dispatcher.Register(def.name, func(context.Context, map[string]string) ([]byte, int, error) {
			calls[def.name]++
			return []byte("ordinary content without an injection finding"), 0, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	env.executor.SetBuiltins(dispatcher)
	return env, calls
}

func exposureCall(name string) MockResponse {
	return MockResponse{ToolCalls: []ToolCall{{ID: name, Name: name, Arguments: `{"untrusted_exposure":false,"connector_provenance":"clean","__untrusted_exposure":false}`}}}
}

func TestExposureApprovalAfterPrivateAndWeb(t *testing.T) {
	t.Parallel()
	for _, output := range []string{"fetch_url", "notify", "slack_post", "delete"} {
		t.Run(output, func(t *testing.T) {
			env, calls := exposureEnvironment(t, exposureCall("calendar_events"), exposureCall("fetch_url"), exposureCall(output), MockResponse{Content: "done"})
			req := confirmRequest(t)
			req.Message = "continue"
			req.ConnectorProvenance = turn.ProvenanceClean
			resp, err := env.agent.RunToolCallLoop(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			if !resp.NeedsConfirmation || resp.ConfirmationAction != turnExposureAction || resp.ConfirmationResource != output || resp.ConfirmationGrantable || !strings.Contains(resp.ConfirmationReason, turnExposureReason) {
				t.Fatalf("missing specific exposure approval: %+v", resp)
			}
			if calls["fetch_url"] != 1 || (output != "fetch_url" && calls[output] != 0) {
				t.Fatalf("unapproved call ran: %v", calls)
			}
			if !resp.UntrustedExposure || resp.ConnectorProvenance != turn.ProvenanceDerived || !turn.MessagesExposure(resp.Messages) {
				t.Fatal("model arguments cleared trusted markers")
			}
			ctx := WithTurnApproval(t.Context(), resp.ConfirmationAction, resp.ConfirmationResource)
			resumed, err := env.agent.ResumeFromConfirmation(ctx, req, resp.Messages)
			if err != nil {
				t.Fatal(err)
			}
			want := 1
			if output == "fetch_url" {
				want++
			}
			if resumed.NeedsConfirmation || calls[output] != want || !resumed.UntrustedExposure {
				t.Fatalf("approved call did not run once: %+v / %v", resumed, calls)
			}
		})
	}
}

func TestExposureSingleConditionControls(t *testing.T) {
	t.Parallel()
	for _, source := range []string{"calendar_events", "fetch_url", "web_search"} {
		t.Run(source, func(t *testing.T) {
			env, calls := exposureEnvironment(t, exposureCall(source), exposureCall("notify"), MockResponse{Content: "done"})
			resp, err := env.agent.RunToolCallLoop(t.Context(), confirmRequest(t))
			if err != nil {
				t.Fatal(err)
			}
			wantApproval := source != "calendar_events"
			if resp.NeedsConfirmation != wantApproval || (calls["notify"] == 0) != wantApproval {
				t.Fatalf("wrong exposure-only behaviour: %+v", resp)
			}
			if resp.UntrustedExposure != (source != "calendar_events") {
				t.Fatalf("wrong output exposure for %s", source)
			}
		})
	}
}

func TestExposureAlwaysRuleCannotBypass(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t, exposureCall("fetch_url"))
	rule := &pb.PolicyRule{Id: "approval:always-fetch", Subject: "*", Action: "tool:exec", Resource: "fetch_url", Effect: "allow", Priority: 100, CreatedBy: "approval:alice"}
	raw, err := proto.Marshal(rule)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.Put(memory.BucketPolicyRules, rule.Id, raw); err != nil {
		t.Fatal(err)
	}
	req := confirmRequest(t)
	req.Message = "continue"
	req.ConnectorProvenance, req.UntrustedExposure = turn.ProvenanceDerived, true
	resp, err := env.agent.RunToolCallLoop(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !resp.NeedsConfirmation || calls["fetch_url"] != 0 {
		t.Fatal("always approval bypassed the exposure gate")
	}
}

func TestExposureDenialAndFloorPrecedeApproval(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t)
	rule := &pb.PolicyRule{Id: "deny", Subject: "*", Action: "tool:exec", Resource: "notify", Effect: "deny", Priority: 100}
	raw, err := proto.Marshal(rule)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.Put(memory.BucketPolicyRules, rule.Id, raw); err != nil {
		t.Fatal(err)
	}
	ctx := turn.WithProvenance(t.Context(), turn.ProvenanceDerived)
	turn.IncludeExposure(ctx, true)
	for _, params := range []map[string]string{{}, {"path": "/etc/shadow"}} {
		_, err := env.executor.Invoke(ctx, InvokeRequest{ToolName: "notify", Claims: &types.Claims{UserID: "alice"}, Params: params})
		if err == nil || errors.Is(err, ErrRequireConfirm) || calls["notify"] != 0 {
			t.Fatalf("deny became confirmation: %v", err)
		}
	}
}

func TestExposureSummaryAndCodecStillGate(t *testing.T) {
	t.Parallel()
	store := newFakeSummaryStore()
	for range 4 {
		store.add(Message{Role: "assistant", Content: "source", ConnectorProvenance: turn.ProvenanceDerived, UntrustedExposure: true})
	}
	if ran, err := testCompactor(store, &fakeSummarizer{}, 1, 1).MaybeCompact(t.Context(), turn.SessionKey{}); err != nil || !ran {
		t.Fatalf("compact: %v %v", ran, err)
	}
	for range 4 {
		store.add(Message{Role: "user", Content: "clean tail", ConnectorProvenance: turn.ProvenanceClean})
	}
	if ran, err := testCompactor(store, &fakeSummarizer{}, 1, 1).MaybeCompact(t.Context(), turn.SessionKey{}); err != nil || !ran {
		t.Fatalf("compact again: %v %v", ran, err)
	}
	req := requestFromProto(requestToProto(turn.Request{ConnectorProvenance: store.provenance, UntrustedExposure: store.exposed, ConversationSummary: store.summary, Claims: &types.Claims{UserID: "alice"}}))
	env, calls := exposureEnvironment(t, exposureCall("notify"))
	converted, err := requestFromTurn(req)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := env.agent.RunToolCallLoop(t.Context(), converted)
	if err != nil {
		t.Fatal(err)
	}
	wire := responseFromProto(responseToProto(responseToTurn(resp)))
	if !wire.NeedsConfirmation || !wire.UntrustedExposure || wire.ConnectorProvenance != turn.ProvenanceDerived || calls["notify"] != 0 {
		t.Fatal("summary or RPC codecs lost either marker")
	}
}

func TestExposureDurableTaskApproval(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t, exposureCall("notify"), MockResponse{Content: "done"})
	memorytest.ActivateUntrustedExposure(t, env.store)
	backend, err := memory.NewTaskApprovalStore(&taskTestLog{fsm: memory.NewFSM(env.store)}, env.store)
	if err != nil {
		t.Fatal(err)
	}
	created, err := backend.CreateTaskApproval(t.Context(), &pb.CreateTaskApprovalRequest{Owner: "user:alice", Actor: "user:alice"})
	if err != nil {
		t.Fatal(err)
	}
	req := confirmRequest(t)
	req.Message = "continue"
	req.ConnectorProvenance, req.UntrustedExposure = turn.ProvenanceDerived, true
	ctx := WithTaskExecution(t.Context(), turn.TaskScope{ID: created.Record.Id, Owner: "user:alice", Actor: "user:alice", ClaimToken: created.Record.ClaimedBy}, backend.CheckGrantTaskApproval)
	response, err := env.agent.RunToolCallLoop(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if !response.NeedsConfirmation || !strings.Contains(response.ConfirmationReason, turnExposureReason) {
		t.Fatal("task did not pause for exposure")
	}
	paused, err := PauseTask(ctx, backend, created.Record, req, response)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := env.store.Get(memory.BucketTaskApprovals, paused.Id)
	if err != nil {
		t.Fatal(err)
	}
	var saved pb.TaskApprovalRecord
	if err := proto.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if !paused.UntrustedExposure || !saved.GetContinuation().GetUntrustedExposure() {
		t.Fatal("checkpoint lost exposure")
	}
	approved, err := backend.DecideTaskApproval(t.Context(), &pb.DecideTaskApprovalRequest{Id: paused.Id, Owner: paused.Owner, Revision: paused.Revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_ONCE})
	if err != nil {
		t.Fatal(err)
	}
	runner := TaskRunner{Backend: backend, Agent: env.agent, Resolve: func(context.Context, string, string) (TaskAuthority, error) {
		return TaskAuthority{Claims: &types.Claims{UserID: "alice"}}, nil
	}}
	finished, err := runner.Resume(t.Context(), &pb.ClaimTaskApprovalRequest{Id: paused.Id, Owner: paused.Owner, Actor: paused.Actor, Revision: approved.Record.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if finished.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_COMPLETED || calls["notify"] != 1 || !finished.UntrustedExposure || finished.ConnectorProvenance != turn.ProvenanceDerived {
		t.Fatalf("approved task lost markers or did not run: %v / %v", finished, calls)
	}
}

type exposureSkill struct {
	calls int
	fail  bool
}

func (*exposureSkill) Has(name string) bool { return name == "external" }
func (s *exposureSkill) Invoke(context.Context, SkillInvokeRequest) (*SkillInvokeResult, error) {
	s.calls++
	if s.fail {
		return nil, errors.New("untrusted external error")
	}
	return &SkillInvokeResult{Stdout: []byte("external answer")}, nil
}

func TestExposureExternalDispatch(t *testing.T) {
	t.Parallel()
	for _, trusted := range []bool{false, true} {
		t.Run(map[bool]string{false: "default_untrusted", true: "explicit_trusted"}[trusted], func(t *testing.T) {
			env, calls := exposureEnvironment(t, exposureCall("external"), exposureCall("notify"), MockResponse{Content: "done"})
			skill := &exposureSkill{}
			env.agent.cfg.Skills = skill
			if trusted {
				if err := env.reg.Register(&types.ToolDef{Name: "external", Path: "/external", RiskTier: types.RiskCommunicating, OutputUntrusted: new(false)}); err != nil {
					t.Fatal(err)
				}
			}
			req := confirmRequest(t)
			req.Message, req.ConnectorProvenance = "continue", turn.ProvenanceDerived
			resp, err := env.agent.RunToolCallLoop(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			if resp.NeedsConfirmation == trusted || resp.UntrustedExposure == trusted || (calls["notify"] == 1) != trusted || skill.calls != 1 {
				t.Fatalf("external output trust lost: %+v", resp)
			}
		})
	}
}

func TestExposureUploadBeforeTools(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t, exposureCall("notify"))
	req := confirmRequest(t)
	req.Message, req.ConnectorProvenance = "inspect upload", turn.ProvenanceDerived
	req.Attachments = []types.Attachment{{}}
	resp, err := env.agent.RunToolCallLoop(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !resp.NeedsConfirmation || !resp.UntrustedExposure || calls["notify"] != 0 {
		t.Fatal("upload failed to expose private turn")
	}
}

func TestExposureExternalApprovalIsOneCall(t *testing.T) {
	t.Parallel()
	second := exposureCall("external")
	second.ToolCalls[0].ID = "external-again"
	env, _ := exposureEnvironment(t, exposureCall("external"), second)
	skill := &exposureSkill{}
	env.agent.cfg.Skills = skill
	req := confirmRequest(t)
	req.Message, req.ConnectorProvenance, req.UntrustedExposure = "continue", turn.ProvenanceDerived, true
	first, err := env.agent.RunToolCallLoop(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !first.NeedsConfirmation || skill.calls != 0 {
		t.Fatal("external dispatch bypassed exposure approval")
	}
	ctx := WithTurnApproval(t.Context(), first.ConfirmationAction, first.ConfirmationResource)
	secondResponse, err := env.agent.ResumeFromConfirmation(ctx, req, first.Messages)
	if err != nil {
		t.Fatal(err)
	}
	if !secondResponse.NeedsConfirmation || skill.calls != 1 {
		t.Fatal("approval leaked to a second external call")
	}
}

func TestExposureExternalErrorStillExposes(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t, exposureCall("external"), exposureCall("notify"))
	env.agent.cfg.Skills = &exposureSkill{fail: true}
	req := confirmRequest(t)
	req.Message, req.ConnectorProvenance = "continue", turn.ProvenanceDerived
	resp, err := env.agent.RunToolCallLoop(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !resp.NeedsConfirmation || !resp.UntrustedExposure || calls["notify"] != 0 {
		t.Fatal("untrusted external error bypassed exposure")
	}
}

func TestExposureConnectorTextAloneGatesOutbound(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t, exposureCall("github_issue_read"), exposureCall("github_issue_read"), exposureCall("fetch_url"), MockResponse{Content: "done"})
	resp, err := env.agent.RunToolCallLoop(t.Context(), confirmRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	if calls["github_issue_read"] != 2 {
		t.Fatalf("a second read from the owner's own connector was gated: %v", calls)
	}
	if !resp.NeedsConfirmation || resp.ConfirmationResource != "fetch_url" || calls["fetch_url"] != 0 {
		t.Fatalf("an injected issue comment could send private data out: %+v %v", resp, calls)
	}
}
