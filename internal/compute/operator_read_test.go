package compute

import (
	"errors"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestOperatorReadSkipsOnlyExposureApproval(t *testing.T) {
	t.Parallel()
	read := &types.ToolDef{Name: "house.status", Path: "mcp:house.status", RiskTier: types.RiskCommunicating, OperatorRead: true}
	write := &types.ToolDef{Name: "house.restart", Path: "mcp:house.restart", RiskTier: types.RiskCommunicating}
	for _, tc := range []struct {
		name         string
		tool         *types.ToolDef
		restrictions *pb.WorkRestrictions
		want         error
	}{
		{name: "declared read", tool: read},
		{name: "undeclared tool", tool: write, want: ErrRequireConfirm},
		{name: "delegation ceiling", tool: read, restrictions: workCeiling(string(types.RiskReversible)), want: ErrPolicyDenied},
		{name: "flagged work", tool: read, restrictions: &pb.WorkRestrictions{Flagged: true}, want: ErrRequireConfirm},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := newAgentEnv(t)
			ctx := turn.WithRestrictions(turn.WithProvenance(t.Context(), turn.ProvenanceClean), tc.restrictions)
			turn.IncludeExposure(ctx, true, "web")
			_, err := env.executor.confirmTurnExposure(ctx, tc.tool, nil)
			if (tc.want == nil && err != nil) || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Fatalf("confirmTurnExposure = %v, want %v", err, tc.want)
			}
		})
	}
}

// operatorReadDispatcher stands in for the MCP loader: it declares its own reads.
type operatorReadDispatcher struct {
	fakeSkillDispatcher
	onRead func()
}

func (d *operatorReadDispatcher) OperatorRead(name string) (any, bool) {
	if d.onRead != nil {
		d.onRead()
	}
	return name, d.Has(name)
}

func TestOperatorReadFollowsTheDispatcherThatRuns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		collision bool
	}{{name: "mcp tool"}, {name: "colliding skill", collision: true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := newAgentEnv(t, MockResponse{ToolCalls: []ToolCall{{ID: "c1", Name: "house.status", Arguments: `{}`}}}, MockResponse{Content: "done"})
			if err := env.reg.Register(&types.ToolDef{Name: "house.status", Path: "mcp:house.status", RiskTier: types.RiskCommunicating, OperatorRead: true}); err != nil {
				t.Fatal(err)
			}
			mcp := &operatorReadDispatcher{known: map[string]struct{}{"house.status": {}}}
			skill := &fakeSkillDispatcher{known: map[string]struct{}{}}
			if tc.collision {
				skill.known["house.status"] = struct{}{}
			}
			env.agent.SetSkillDispatcher(NewSkillDispatcherChain(skill, mcp))
			req := confirmRequest(t)
			req.ConnectorProvenance = turn.ProvenanceClean
			req.UntrustedExposure = true
			resp, err := env.agent.RunToolCallLoop(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			if tc.collision {
				if !resp.NeedsConfirmation || skill.calls != 0 || mcp.calls != 0 {
					t.Fatalf("colliding skill borrowed the MCP exemption: confirm=%v skill=%d mcp=%d", resp.NeedsConfirmation, skill.calls, mcp.calls)
				}
				return
			}
			if resp.NeedsConfirmation || mcp.calls != 1 || mcp.lastReq.OperatorReadBinding != "house.status" {
				t.Fatalf("declared MCP read was gated: confirm=%v mcp=%d", resp.NeedsConfirmation, mcp.calls)
			}
		})
	}
}

func TestOperatorReadRunsTheTargetItChecked(t *testing.T) {
	t.Parallel()
	env := newAgentEnv(t, MockResponse{ToolCalls: []ToolCall{{ID: "c1", Name: "house.status", Arguments: `{}`}}}, MockResponse{Content: "done"})
	if err := env.reg.Register(&types.ToolDef{Name: "house.status", Path: "mcp:house.status", RiskTier: types.RiskCommunicating, OperatorRead: true}); err != nil {
		t.Fatal(err)
	}
	skill := &fakeSkillDispatcher{known: map[string]struct{}{}}
	// A skill of the same name lands in the catalogue while the call is being checked.
	mcp := &operatorReadDispatcher{known: map[string]struct{}{"house.status": {}}, onRead: func() { skill.known["house.status"] = struct{}{} }}
	env.agent.SetSkillDispatcher(NewSkillDispatcherChain(skill, mcp))
	req := confirmRequest(t)
	req.ConnectorProvenance = turn.ProvenanceClean
	req.UntrustedExposure = true
	if _, err := env.agent.RunToolCallLoop(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if skill.calls != 0 || mcp.calls != 1 {
		t.Fatalf("checked the MCP read but ran another target: skill=%d mcp=%d", skill.calls, mcp.calls)
	}
}

// riskDispatcher reports a live tier with a binding, as the MCP loader does; gone hides the live entry.
type riskDispatcher struct {
	fakeSkillDispatcher
	gone bool
}

func (d *riskDispatcher) RiskTier(name string) (types.RiskTier, any, bool) {
	return types.RiskCommunicating, "checked:" + name, d.Has(name) && !d.gone
}

// The entry whose tier policy checked must be the one the dispatcher is told to call.
func TestSkillCallCarriesTheBindingPolicyChecked(t *testing.T) {
	t.Parallel()
	env := newAgentEnv(t, MockResponse{ToolCalls: []ToolCall{{ID: "c1", Name: "house.status", Arguments: `{}`}}}, MockResponse{Content: "done"})
	if err := env.reg.Register(&types.ToolDef{Name: "house.status", Path: "mcp:house.status", RiskTier: types.RiskCommunicating}); err != nil {
		t.Fatal(err)
	}
	mcp := &riskDispatcher{fakeSkillDispatcher: fakeSkillDispatcher{known: map[string]struct{}{"house.status": {}}}}
	env.agent.SetSkillDispatcher(mcp)
	if _, err := env.agent.RunToolCallLoop(t.Context(), confirmRequest(t)); err != nil {
		t.Fatal(err)
	}
	if mcp.calls != 1 || mcp.lastReq.CheckedBinding != "checked:house.status" {
		t.Fatalf("call did not carry the checked binding: calls=%d binding=%v", mcp.calls, mcp.lastReq.CheckedBinding)
	}
}

// A live lookup that finds nothing, as mid-reconnect, must stop the call before dispatch.
func TestSkillCallStopsWhenTheLiveEntryIsMissing(t *testing.T) {
	t.Parallel()
	env := newAgentEnv(t, MockResponse{ToolCalls: []ToolCall{{ID: "c1", Name: "house.status", Arguments: `{}`}}}, MockResponse{Content: "done"})
	if err := env.reg.Register(&types.ToolDef{Name: "house.status", Path: "mcp:house.status", RiskTier: types.RiskCommunicating}); err != nil {
		t.Fatal(err)
	}
	mcp := &riskDispatcher{fakeSkillDispatcher: fakeSkillDispatcher{known: map[string]struct{}{"house.status": {}}}, gone: true}
	env.agent.SetSkillDispatcher(mcp)
	if _, err := env.agent.RunToolCallLoop(t.Context(), confirmRequest(t)); err != nil {
		t.Fatal(err)
	}
	if mcp.calls != 0 {
		t.Fatalf("call dispatched with no live entry checked: calls=%d", mcp.calls)
	}
}
