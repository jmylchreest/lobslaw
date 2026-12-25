package compute

import (
	"context"
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestExposedActionsResearchAndApproval(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"notify", "shell"} {
		t.Run(action, func(t *testing.T) {
			env, calls := exposureEnvironment(t, exposureCall("fetch_url"), exposureCall("web_search"), exposureCall("fetch_url"), exposureCall("write_file"), exposureCall(action), exposureCall(action), MockResponse{Content: "done"})
			dispatcher := env.executor.builtins.(*testDispatcher)
			fetch := dispatcher.fns["fetch_url"]
			dispatcher.fns["fetch_url"] = func(ctx context.Context, params map[string]string) ([]byte, int, error) {
				turn.IncludeExposure(ctx, true)
				return fetch(ctx, params)
			}
			for name, risk := range map[string]types.RiskTier{"shell": types.RiskIrreversible, "write_file": types.RiskReversible} {
				if err := env.reg.Register(&types.ToolDef{Name: name, Path: BuiltinScheme + name, RiskTier: risk}); err != nil {
					t.Fatal(err)
				}
				if err := dispatcher.Register(name, func(_ context.Context, _ map[string]string) ([]byte, int, error) {
					calls[name]++
					return []byte("ok"), 0, nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			req := confirmRequest(t)
			req.ConnectorProvenance = turn.ProvenanceClean
			first, err := env.agent.RunToolCallLoop(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			if !first.NeedsConfirmation || first.ConfirmationGrantable || first.ConfirmationAction != turnExposureAction || first.ConfirmationResource != action || !strings.Contains(first.ConfirmationReason, "this turn read untrusted content from fetch_url") {
				t.Fatalf("missing exposure approval: %+v", first)
			}
			if calls["fetch_url"] != 2 || calls["web_search"] != 1 || calls["write_file"] != 1 || calls[action] != 0 {
				t.Fatalf("research or workspace write gated, or outbound ran: %v", calls)
			}
			resumed, err := env.agent.ResumeFromConfirmation(WithTurnApproval(t.Context(), first.ConfirmationAction, first.ConfirmationResource), req, first.Messages)
			if err != nil {
				t.Fatal(err)
			}
			if !resumed.NeedsConfirmation || calls[action] != 1 || !strings.Contains(resumed.ConfirmationReason, exposedActionsReason) || strings.Contains(resumed.ConfirmationReason, "from ") {
				t.Fatalf("per-call approval or generic resumed reason lost: %+v / %v", resumed, calls)
			}
		})
	}
}

func TestExposedActionsModesAndIsolation(t *testing.T) {
	t.Parallel()
	for _, mode := range []types.ExposedActions{"", types.ExposedActionsApprove, types.ExposedActionsDeny, types.ExposedActionsOff, "typo"} {
		t.Run(string(mode), func(t *testing.T) {
			env, calls := exposureEnvironment(t)
			ctx := turn.WithProvenance(t.Context(), turn.ProvenanceClean)
			turn.IncludeExposure(ctx, true, "fetch_url")
			bot := &BotProfile{ID: "research", ExposedActions: mode}
			_, err := env.executor.Invoke(withExposedActions(ctx, bot), InvokeRequest{Claims: &types.Claims{UserID: "alice"}, ToolName: "notify"})
			switch mode {
			case types.ExposedActionsDeny:
				if !errors.Is(err, ErrPolicyDenied) || !strings.Contains(err.Error(), "exposed_actions") || !strings.Contains(err.Error(), "fetch_url") || calls["notify"] != 0 {
					t.Fatalf("deny did not refuse with setting and source: %v / %v", err, calls)
				}
			case types.ExposedActionsOff:
				if err != nil || calls["notify"] != 1 {
					t.Fatalf("off did not restore behaviour: %v / %v", err, calls)
				}
			default:
				if !errors.Is(err, ErrRequireConfirm) || calls["notify"] != 0 {
					t.Fatalf("missing default/fail-closed approval: %v / %v", err, calls)
				}
			}
			// Every other bot gets the default even when called under a parent's off or deny setting.
			other := withExposedActions(withExposedActions(ctx, bot), &BotProfile{ID: "other"})
			if _, err := env.executor.Invoke(other, InvokeRequest{Claims: &types.Claims{UserID: "alice"}, ToolName: "notify"}); !errors.Is(err, ErrRequireConfirm) {
				t.Fatalf("setting leaked to another bot: %v", err)
			}
			clean := withExposedActions(turn.WithProvenance(t.Context(), turn.ProvenanceClean), bot)
			if _, err := env.executor.Invoke(clean, InvokeRequest{Claims: &types.Claims{UserID: "alice"}, ToolName: "notify"}); err != nil {
				t.Fatalf("unexposed turn changed: %v", err)
			}
			turn.IncludeProvenance(ctx, turn.ProvenanceDerived)
			want := ErrRequireConfirm
			if mode == types.ExposedActionsDeny {
				want = ErrPolicyDenied
			}
			for _, name := range []string{"fetch_url", "notify"} {
				if _, err := env.executor.Invoke(withExposedActions(ctx, bot), InvokeRequest{Claims: &types.Claims{UserID: "alice"}, ToolName: name}); !errors.Is(err, want) || !strings.Contains(err.Error(), turnExposureReason) {
					t.Fatalf("setting weakened private-data rule for %s: %v", name, err)
				}
			}
		})
	}
}

func TestExposedActionsRunAndResumeBotSetting(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t, exposureCall("fetch_url"), exposureCall("notify"), exposureCall("notify"), MockResponse{Content: "done"})
	req := confirmRequest(t)
	req.Bot = &BotProfile{ID: "worker", ExposedActions: types.ExposedActionsDeny}
	req.ConnectorProvenance = turn.ProvenanceClean
	first, err := env.agent.RunToolCallLoop(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if first.NeedsConfirmation || calls["notify"] != 0 {
		t.Fatalf("bot deny ignored at turn start: %+v / %v", first, calls)
	}
	found := false
	for _, message := range first.Messages {
		if strings.Contains(message.Content, "exposed_actions") {
			found = true
		}
	}
	if !found {
		t.Fatal("denial reason missing from transcript")
	}
	env, calls = exposureEnvironment(t, exposureCall("fetch_url"), exposureCall("notify"), MockResponse{Content: "done"})
	req = confirmRequest(t)
	req.ConnectorProvenance = turn.ProvenanceClean
	first, err = env.agent.RunToolCallLoop(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !first.NeedsConfirmation {
		t.Fatal("default did not pause")
	}
	req.Bot = &BotProfile{ID: "worker", ExposedActions: types.ExposedActionsDeny}
	resumed, err := env.agent.ResumeFromConfirmation(WithTurnApproval(t.Context(), first.ConfirmationAction, first.ConfirmationResource), req, first.Messages)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.NeedsConfirmation || calls["notify"] != 0 {
		t.Fatalf("current bot denial ignored on resume: %+v / %v", resumed, calls)
	}
}

func TestExposedActionsReusableGrantsCannotBypass(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t, exposureCall("fetch_url"), exposureCall("notify"), MockResponse{Content: "done"})
	rule := &pb.PolicyRule{Id: "approval:always-notify", Subject: "*", Action: "tool:exec", Resource: "notify", Effect: "allow", Priority: 100, CreatedBy: "approval:alice"}
	raw, err := proto.Marshal(rule)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.Put(memory.BucketPolicyRules, rule.Id, raw); err != nil {
		t.Fatal(err)
	}
	req := confirmRequest(t)
	req.Channel, req.ChannelID = "rest", "exposed-grants"
	env.executor.SetSessionApprovals(NewSessionApprovals())
	for _, action := range []string{"tool:exec", turnExposureAction} {
		grantCtx := turn.WithIdentity(t.Context(), env.agent.TurnIdentityFor(req))
		if !env.executor.approvals.Grant(grantCtx, action, "notify") || !env.executor.approvals.Granted(grantCtx, action, "notify") {
			t.Fatal("session grant not recorded")
		}
	}
	req.ConnectorProvenance = turn.ProvenanceClean
	resp, err := env.agent.RunToolCallLoop(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !resp.NeedsConfirmation || resp.ConfirmationGrantable || calls["notify"] != 0 {
		t.Fatalf("reusable approval bypassed gate: %+v / %v", resp, calls)
	}
}

func TestExposedActionsExternalRetrievalNames(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"fetch_url", "web_search"} {
		t.Run(name, func(t *testing.T) {
			env := newAgentEnv(t)
			ctx := turn.WithProvenance(t.Context(), turn.ProvenanceClean)
			turn.IncludeExposure(ctx, true, "external")
			if err := env.executor.checkSkillPolicy(ctx, &types.Claims{UserID: "alice"}, name, false, ""); !errors.Is(err, ErrRequireConfirm) {
				t.Fatalf("unregistered skill borrowed retrieval name: %v", err)
			}
			builtinEnv, _ := exposureEnvironment(t)
			if err := builtinEnv.executor.checkSkillPolicy(ctx, &types.Claims{UserID: "alice"}, name, false, ""); !errors.Is(err, ErrRequireConfirm) {
				t.Fatalf("skill borrowed a builtin retrieval definition: %v", err)
			}
			if err := env.reg.Register(&types.ToolDef{Name: name, Path: "mcp:external." + name, RiskTier: types.RiskCommunicating}); err != nil {
				t.Fatal(err)
			}
			if _, err := env.executor.Invoke(ctx, InvokeRequest{Claims: &types.Claims{UserID: "alice"}, ToolName: name}); !errors.Is(err, ErrRequireConfirm) {
				t.Fatalf("external retrieval-name collision escaped gate: %v", err)
			}
		})
	}
}
