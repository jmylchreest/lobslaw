package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type summaryMCPRegistry struct {
	stdioMCPRegistry
	servers []MCPServerView
}

func (*summaryMCPRegistry) RemoteAddTarget(raw string) (*url.URL, error) { return url.Parse(raw) }
func (r *summaryMCPRegistry) ListServers() []MCPServerView               { return r.servers }

type mcpConfirmationFixture struct {
	gate             func(context.Context, *types.Claims, map[string]string) error
	args             map[string]string
	action, resource string
}

func summaryFixture(t *testing.T, field, value string) mcpConfirmationFixture {
	t.Helper()
	reg := &summaryMCPRegistry{}
	f := mcpConfirmationFixture{gate: MCPAddGate(reg), args: map[string]string{"name": "files", "command": "mcp-files"}}
	switch field {
	case "stdio name", "stdio command", "stdio args", "stdio env keys":
		switch field {
		case "stdio name":
			f.args["name"] = value
		case "stdio command":
			f.args["command"] = value
		case "stdio args":
			raw, _ := json.Marshal([]string{value})
			f.args["args"] = string(raw)
		case "stdio env keys":
			raw, _ := json.Marshal(map[string]string{value: "private-value"})
			f.args["env"] = string(raw)
		}
		spec, err := mcpAddSpec(f.args)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(spec)
		f.action, f.resource = MCPStdioAddAction, fmt.Sprintf("%s %x", f.args["name"], sha256.Sum256(raw))
	case "remote name":
		f.args = map[string]string{"name": value, "url": "https://mcp.example/sse"}
		f.action, f.resource = MCPRemoteAddAction, value+" "+f.args["url"]
	default:
		server, tool, sum := "files", "read", strings.Repeat("a", 64)
		p := MCPPendingTool{Tool: tool, Change: "changed", SHA256: sum,
			Previous: &MCPToolText{Description: "Read files.", Schema: `{}`},
			Proposed: MCPToolText{Description: "Read shared files.", Schema: `{}`}}
		switch field {
		case "approve server":
			server = value
		case "approve tool":
			tool, p.Tool = value, value
		case "approve description":
			p.Proposed.Description = value
		case "approve schema":
			p.Proposed.Schema = value
		case "approve previous description":
			p.Previous.Description = value
		case "approve previous schema":
			p.Previous.Schema = value
		default:
			t.Fatalf("unknown summary field %q", field)
		}
		reg.servers = []MCPServerView{{Name: server, Pending: []MCPPendingTool{p}}}
		f.gate, f.args = MCPApproveGate(reg), map[string]string{"server": server, "tool": tool, "sha256": sum}
		f.action, f.resource = MCPApproveToolAction, server+"."+tool+" "+sum
	}
	return f
}

func TestMCPConfirmationSummaryLimit(t *testing.T) {
	t.Parallel()
	const summaryLimit = 2978
	for _, field := range []string{
		"stdio name", "stdio command", "stdio args", "stdio env keys", "remote name",
		"approve server", "approve tool", "approve description", "approve schema",
		"approve previous description", "approve previous schema",
	} {
		t.Run(field, func(t *testing.T) {
			t.Parallel()
			const literal = "é😀<&>"
			base := summaryFixture(t, field, literal)
			req, ok := errors.AsType[*compute.ConfirmationRequest](base.gate(t.Context(), nil, base.args))
			if !ok {
				t.Fatal("ordinary specification did not prompt")
			}
			if req.Action != base.action || req.Resource != base.resource {
				t.Fatal("confirmation does not bind the full specification")
			}
			for _, size := range []int{len(req.Summary), summaryLimit - 1, summaryLimit, summaryLimit + 1} {
				t.Run(fmt.Sprint(size), func(t *testing.T) {
					padding := strings.Repeat("x", size-len(req.Summary))
					f := summaryFixture(t, field, literal+padding)
					want := strings.ReplaceAll(req.Summary, literal, literal+padding)
					if len(want) != size {
						t.Fatalf("fixture summary length = %d, want %d", len(want), size)
					}
					for _, approved := range []bool{false, true} {
						ctx := t.Context()
						if approved {
							ctx = compute.WithTurnApproval(ctx, f.action, f.resource)
						}
						err := f.gate(ctx, nil, f.args)
						if size > summaryLimit {
							if err == nil || errors.Is(err, compute.ErrRequireConfirm) || !strings.Contains(err.Error(), "2978-byte limit") {
								t.Fatalf("oversized summary (approved=%v) was not refused before prompting: %v", approved, err)
							}
							continue
						}
						if approved {
							if err != nil {
								t.Fatalf("legitimate exact approval refused: %v", err)
							}
							continue
						}
						got, ok := errors.AsType[*compute.ConfirmationRequest](err)
						if !ok || got.Summary != want || got.Grantable {
							t.Fatalf("full literal summary changed or did not prompt: %v", err)
						}
						if utf8.RuneCountInString("Confirmation required\n"+got.Summary) > 3000 ||
							len(utf16.Encode([]rune("Confirmation required: "+got.Summary))) > 4096 {
							t.Fatal("accepted summary exceeds a renderer's limit")
						}
					}
				})
			}
		})
	}
}

func TestMCPLegacyConfirmationSizeBound(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"memory", "raft", "peer"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			env := newAgentEnv(t, compute.MockResponse{Content: "done"}, compute.MockResponse{Content: "done"},
				compute.MockResponse{Content: "done"}, compute.MockResponse{Content: "done"})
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
			for i, record := range []struct{ oversized, prepared bool }{{false, false}, {true, true}, {false, true}, {true, false}} {
				command := "mcp-files"
				if record.oversized {
					command = strings.Repeat("x", 3000)
				}
				f := summaryFixture(t, "stdio command", command)
				raw, _ := json.Marshal(f.args)
				call := turn.ToolCall{ID: "call-1", Name: MCPAddTool, Arguments: string(raw)}
				cont := &turn.Continuation{Request: turn.Request{TurnID: "turn-1", Claims: &types.Claims{UserID: "alice"}},
					Messages: []turn.Message{{Role: "user", Content: "add files"}, {Role: "assistant", ToolCalls: []turn.ToolCall{call}},
						{Role: "tool", ToolCallID: call.ID, Content: compute.ErrRequireConfirm.Error()}}}
				if record.prepared {
					cont.Messages[2].PreparedToolCall = &turn.PreparedToolCall{CallID: call.ID, ToolName: call.Name,
						TurnID: cont.Request.TurnID, OriginalArguments: call.Arguments, Params: maps.Clone(f.args),
						Approvals: []turn.PreparedApproval{{Action: f.action, Resource: f.resource}}}
				}
				wire := &pb.PromptRecord{TurnId: cont.Request.TurnID, Action: f.action, Resource: f.resource, Continuation: turn.EncodeContinuation(cont)}
				if path != "memory" {
					encoded, err := proto.Marshal(wire)
					if err != nil {
						t.Fatal(err)
					}
					wire = &pb.PromptRecord{}
					if err := proto.Unmarshal(encoded, wire); err != nil {
						t.Fatal(err)
					}
					cont, err = turn.DecodeContinuation(wire.Continuation, turn.BudgetCaps{})
					if err != nil {
						t.Fatal(err)
					}
					cont.Request.TurnID = wire.TurnId
				}
				before := reg.additions
				var err error
				var refusal string
				var needsConfirmation bool
				if path == "peer" {
					var resp *pb.ResumeTurnResponse
					resp, err = compute.NewTurnServer(env.agent).ResumeTurn(t.Context(), &pb.ResumeTurnRequest{
						Request: &pb.RunTurnRequest{TurnId: wire.TurnId, Claims: wire.Continuation.Claims},
						Prior:   wire.Continuation.Messages, ApprovalAction: wire.Action, ApprovalResource: wire.Resource})
					if resp != nil && resp.Response != nil && len(resp.Response.ToolCalls) == 1 {
						refusal, needsConfirmation = resp.Response.ToolCalls[0].Error, resp.Response.NeedsConfirmation
					}
				} else {
					ctx := turn.WithTurnApproval(t.Context(), wire.Action, wire.Resource)
					var resp *turn.Response
					resp, err = env.agent.Resume(ctx, cont.Request, cont.Messages)
					if resp != nil && len(resp.ToolCalls) == 1 {
						refusal, needsConfirmation = resp.ToolCalls[0].Error, resp.NeedsConfirmation
					}
				}
				if record.oversized {
					if err != nil || needsConfirmation || !strings.Contains(refusal, "2978-byte limit") || reg.additions != before {
						t.Fatalf("record %d: oversized approval was not refused: additions=%d, refusal=%q, err=%v", i, reg.additions-before, refusal, err)
					}
				} else if err != nil || needsConfirmation || refusal != "" || reg.additions != before+1 {
					t.Fatalf("record %d: ordinary approval failed: additions=%d, err=%v", i, reg.additions-before, err)
				}
			}
		})
	}
}
