package gateway

import (
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestConsoleFreshSessionExposureSources(t *testing.T) {
	t.Parallel()
	for _, source := range []string{"owner", "clean_memory", "exposed_memory"} {
		t.Run(source, func(t *testing.T) {
			key, err := crypto.GenerateKey()
			if err != nil {
				t.Fatal(err)
			}
			store, err := memory.OpenStore(filepath.Join(t.TempDir(), "state.db"), key)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := store.Close(); err != nil {
					t.Error(err)
				}
			})
			if source != "owner" {
				rec := &pb.EpisodicRecord{Id: "memory", Event: "reminder stretch", Context: "reminder stretch remembered", Owner: "user:alice", Visibility: pb.Visibility_VISIBILITY_PRIVATE, Timestamp: timestamppb.Now(), UntrustedExposure: source == "exposed_memory", ConnectorProvenance: turn.ProvenanceClean}
				raw, err := proto.Marshal(rec)
				if err != nil {
					t.Fatal(err)
				}
				if err := store.Put(memory.BucketEpisodicRecords, rec.Id, raw); err != nil {
					t.Fatal(err)
				}
			}
			registry, builtins := tools.NewRegistry(), tools.NewBuiltins()
			if err := registry.Register(tools.ShellToolDef()); err != nil {
				t.Fatal(err)
			}
			if err := tools.RegisterShellBuiltin(builtins, registry); err != nil {
				t.Fatal(err)
			}
			engine := policy.NewEngine(store, nil)
			engine.SetDefaults([]types.PolicyRule{{ID: "allow", Subject: "*", Action: "*", Resource: "*", Effect: types.EffectAllow}})
			executor := compute.NewExecutor(registry, engine, nil, compute.ExecutorConfig{}, nil)
			executor.SetBuiltins(builtins)
			provider := compute.NewMockProvider(
				compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "ls", Name: "shell_command", Arguments: `{"command":"ls /"}`}}},
				compute.MockResponse{Content: "done"},
				compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "again", Name: "shell_command", Arguments: `{"command":"ls /"}`}}},
			)
			agent, err := compute.NewAgent(compute.AgentConfig{Provider: provider, Registry: registry, Executor: executor, ContextEngine: compute.NewContextEngine(compute.ContextEngineConfig{Store: store}), Soul: func() *types.SoulConfig { return &types.SoulConfig{Name: "Hob"} }})
			if err != nil {
				t.Fatal(err)
			}
			server := NewServer(RESTConfig{}, agent)
			claims := &types.Claims{UserID: "alice", Scope: "owner"}
			ref := SessionRef{Channel: "rest", ChannelID: restSessionID("alice", "fresh"), UserID: "alice"}
			if prior := server.conv.Load(t.Context(), ref); len(prior.Messages) != 0 || prior.UntrustedExposure {
				t.Fatalf("session is not fresh: %+v", prior)
			}
			run := func(id string) messageResponse {
				t.Helper()
				out, err := server.runConsoleChat(t.Context(), claims, messageRequest{SessionID: "fresh", TurnID: id, Message: "reminder stretch"}, nil, func() chatResponder { return &restResponder{} }, nil)
				if err != nil {
					t.Fatal(err)
				}
				return out
			}
			out := run("first")
			exposed := source == "exposed_memory"
			if out.NeedsConfirmation != exposed {
				t.Fatalf("fresh %s: confirmation=%v reason=%s calls=%+v", source, out.NeedsConfirmation, out.ConfirmationReason, out.ToolCalls)
			}
			if len(out.ToolCalls) != 1 || !exposed && (out.ToolCalls[0].Error != "" || out.ToolCalls[0].ExitCode != 0) {
				t.Fatalf("shell did not reach expected boundary: %+v", out.ToolCalls)
			}
			if exposed && strings.Contains(out.ConfirmationReason, "tool:exposed_turn") {
				t.Fatalf("internal approval name leaked: %s", out.ConfirmationReason)
			}
			if source != "owner" && !strings.Contains(provider.Calls()[0].Messages[len(provider.Calls()[0].Messages)-1].Content, "remembered") {
				t.Fatal("real passive recall did not run")
			}
			if !server.conv.Load(t.Context(), ref).UntrustedExposure {
				t.Fatal("exposure was not retained")
			}
			if !exposed {
				if next := run("second"); !next.NeedsConfirmation {
					t.Fatal("shell output lost exposure on the next turn")
				}
			}
		})
	}
}
