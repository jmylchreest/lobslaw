package compute

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// A subprocess with no policy still reports, so "no sandbox" is a
// recorded fact rather than an absent field.
func TestExecutorSubprocessCarriesConfinement(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	path := writeScript(t, t.TempDir(), "ok.sh", `exit 0`)
	if err := env.reg.Register(&types.ToolDef{Name: "ok", Path: path, RiskTier: types.RiskReversible}); err != nil {
		t.Fatal(err)
	}
	res, err := env.executor.Invoke(context.Background(), InvokeRequest{ToolName: "ok", Claims: &types.Claims{UserID: "alice"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Confinement == nil || res.Confinement.Sandboxed || res.Confinement.String() != "none" {
		t.Errorf("Confinement = %+v, want an unsandboxed report", res.Confinement)
	}
	// And onto the invocation the span is built from.
	var inv ToolInvocation
	invocationResult(&inv, res)
	if inv.Confinement != res.Confinement {
		t.Error("invocationResult dropped the report")
	}
}

func TestBuiltinRecordsConfinement(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	dispatcher := newTestDispatcher()
	_ = dispatcher.Register("confined", func(ctx context.Context, _ map[string]string) ([]byte, int, error) {
		RecordConfinement(ctx, sandbox.EnforcementReport{Sandboxed: true, NoNewPrivs: true})
		return nil, 0, nil
	})
	_ = dispatcher.Register("inprocess", func(context.Context, map[string]string) ([]byte, int, error) {
		return nil, 0, nil
	})
	env.executor.SetBuiltins(dispatcher)
	for _, name := range []string{"confined", "inprocess"} {
		if err := env.reg.Register(&types.ToolDef{Name: name, Path: BuiltinScheme + name, RiskTier: types.RiskReversible}); err != nil {
			t.Fatal(err)
		}
	}
	invoke := func(name string) *InvokeResult {
		res, err := env.executor.Invoke(context.Background(), InvokeRequest{ToolName: name, Claims: &types.Claims{UserID: "alice"}})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if r := invoke("confined").Confinement; r == nil || !r.NoNewPrivs {
		t.Errorf("confined builtin Confinement = %+v", r)
	}
	if r := invoke("inprocess").Confinement; r != nil {
		t.Errorf("an in-process builtin claimed confinement %+v", r)
	}
}

// The skill path carries the report onto the invocation and WARNs for
// what did not apply.
func TestSkillConfinementReachesTheInvocationAndWarns(t *testing.T) {
	t.Parallel()
	const tool = "skill-confinement-probe"
	var logs bytes.Buffer
	rep := &sandbox.EnforcementReport{Sandboxed: true, NoNewPrivs: true, Missing: []string{sandbox.MechLandlock}}
	a, err := NewAgent(AgentConfig{
		Provider: NewMockProvider(MockResponse{ToolCalls: []ToolCall{{ID: "tc", Name: tool}}}, MockResponse{Content: "done"}),
		Skills:   &fakeSkillDispatcher{known: map[string]struct{}{tool: {}}, response: &SkillInvokeResult{Confinement: rep}},
		Logger:   slog.New(slog.NewTextHandler(&logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	budget, _ := NewTurnBudget(BudgetCaps{})
	resp, err := a.RunToolCallLoop(context.Background(), ProcessMessageRequest{Message: "go", Claims: &types.Claims{UserID: "alice"}, Budget: budget})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Confinement != rep {
		t.Fatalf("the report did not reach the invocation: %+v", resp.ToolCalls)
	}
	if !strings.Contains(logs.String(), "tool="+tool+" mechanism=landlock") {
		t.Errorf("no degraded WARN:\n%s", logs.String())
	}
}
