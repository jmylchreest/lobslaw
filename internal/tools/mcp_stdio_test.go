package tools

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type stdioMCPRegistry struct {
	MCPRegistry
	additions int
	spec      MCPServerSpec
}

func (*stdioMCPRegistry) NameFree(string) error { return nil }

func (r *stdioMCPRegistry) AddServer(_ context.Context, _ string, spec MCPServerSpec) error {
	r.additions++
	r.spec = spec
	return nil
}

func TestStdioMCPAddRequiresExactConfirmation(t *testing.T) {
	t.Parallel()
	gate := MCPAddGate(&stdioMCPRegistry{})
	args := map[string]string{
		"name": "files", "command": "/usr/bin/mcp-files",
		"args": `["--root","/data/shared files"]`,
		"env":  `{"TOKEN":"private-value","CACHE":"private-path"}`,
	}
	err := gate(t.Context(), nil, args)
	req, ok := errors.AsType[*compute.ConfirmationRequest](err)
	if !ok || !errors.Is(err, compute.ErrRequireConfirm) {
		t.Fatalf("expected confirmation, got %v", err)
	}
	if req.Action != MCPStdioAddAction || req.Grantable {
		t.Fatalf("unexpected confirmation: %+v", req)
	}
	for _, text := range []string{`"files"`, `"/usr/bin/mcp-files"`, `["--root" "/data/shared files"]`, `["CACHE" "TOKEN"]`} {
		if !strings.Contains(req.Summary, text) {
			t.Errorf("summary %q missing %q", req.Summary, text)
		}
	}
	for _, secret := range []string{"private-value", "private-path"} {
		if strings.Contains(err.Error()+req.Resource, secret) {
			t.Fatal("confirmation includes an env value")
		}
	}
	approved := compute.WithTurnApproval(t.Context(), req.Action, req.Resource)
	if err := gate(approved, nil, args); err != nil {
		t.Fatalf("approved addition refused: %v", err)
	}
	for key, value := range map[string]string{
		"name": "other", "command": "/usr/bin/other",
		"args": `["--root","/other"]`, "env": `{"TOKEN":"changed"}`,
	} {
		changed := maps.Clone(args)
		changed[key] = value
		if err := gate(approved, nil, changed); !errors.Is(err, compute.ErrRequireConfirm) {
			t.Errorf("approval carried over to changed %s: %v", key, err)
		}
	}
	for _, invalid := range []map[string]string{
		{"name": "files"},
		{"name": "files", "command": "mcp-files", "args": `{"bad":true}`},
		{"name": "files", "command": "mcp-files", "env": `["bad"]`},
	} {
		err := gate(t.Context(), nil, invalid)
		if err == nil || errors.Is(err, compute.ErrRequireConfirm) {
			t.Errorf("invalid specification should be refused: %v", err)
		}
	}
}

func TestStdioMCPAddConfirmationReachesUserAndResumes(t *testing.T) {
	t.Parallel()
	env := newAgentEnv(t,
		compute.MockResponse{ToolCalls: []compute.ToolCall{{
			ID: "call-1", Name: MCPAddTool,
			Arguments: `{"name":"files","command":"/usr/bin/mcp-files","args":["--root","/data"],"env":{"TOKEN":"private-value"}}`,
		}}},
		compute.MockResponse{Content: "added"},
	)
	reg := &stdioMCPRegistry{}
	builtins := NewBuiltins()
	if err := RegisterMCPManagementBuiltins(builtins, MCPManagementConfig{Registry: reg}); err != nil {
		t.Fatal(err)
	}
	if err := env.reg.Register(mcpAddToolDef(false)); err != nil {
		t.Fatal(err)
	}
	env.executor.SetBuiltins(builtins)
	env.executor.RegisterOperationGate(MCPAddTool, MCPAddGate(reg))
	req := compute.ProcessMessageRequest{
		Message: "add the files server", TurnID: "turn-1",
		Claims: &types.Claims{UserID: "alice"}, Budget: mkBudget(t, compute.BudgetCaps{}),
	}
	resp, err := env.agent.RunToolCallLoop(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !resp.NeedsConfirmation || reg.additions != 0 {
		t.Fatalf("addition did not pause for confirmation: %+v, additions=%d", resp, reg.additions)
	}
	for _, text := range []string{"files", "/usr/bin/mcp-files", "--root", "/data", "TOKEN"} {
		if !strings.Contains(resp.ConfirmationReason, text) {
			t.Errorf("user-facing reason missing %q: %q", text, resp.ConfirmationReason)
		}
	}
	if strings.Contains(resp.ConfirmationReason+resp.ConfirmationResource, "private-value") {
		t.Fatal("user-facing confirmation includes an env value")
	}
	approved := compute.WithTurnApproval(t.Context(), resp.ConfirmationAction, resp.ConfirmationResource)
	resumed, err := env.agent.ResumeFromConfirmation(approved, req, resp.Messages)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.NeedsConfirmation || reg.additions != 1 || reg.spec.Command != "/usr/bin/mcp-files" || reg.spec.Env["TOKEN"] != "private-value" {
		t.Fatalf("approved addition did not proceed: additions=%d, confirmation=%v", reg.additions, resumed.NeedsConfirmation)
	}
}

func TestStdioMCPAddRefusesIncompleteAndLegacyApprovals(t *testing.T) {
	t.Parallel()
	gate := MCPAddGate(&stdioMCPRegistry{})
	args := map[string]string{"name": "files", "command": "mcp-files"}
	err := gate(t.Context(), nil, args)
	confirmation, ok := errors.AsType[*compute.ConfirmationRequest](err)
	if !ok {
		t.Fatalf("expected confirmation, got %v", err)
	}
	for _, approval := range []struct{ action, resource string }{
		{"", ""},
		{MCPStdioAddAction, ""},
		{"", confirmation.Resource},
		{MCPStdioAddAction, "files"},
		{MCPRemoteAddAction, confirmation.Resource},
	} {
		ctx := compute.WithTurnApproval(t.Context(), approval.action, approval.resource)
		if err := gate(ctx, nil, args); !errors.Is(err, compute.ErrRequireConfirm) {
			t.Errorf("incomplete approval %+v accepted: %v", approval, err)
		}
	}
	ctx := compute.WithTurnApproval(t.Context(), confirmation.Action, confirmation.Resource)
	if err := gate(ctx, nil, args); err != nil {
		t.Fatalf("exact approval with empty optional fields refused: %v", err)
	}
	if err := gate(ctx, nil, args); !errors.Is(err, compute.ErrRequireConfirm) {
		t.Fatalf("one-operation approval reused: %v", err)
	}
}
