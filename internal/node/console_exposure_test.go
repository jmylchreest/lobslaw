package node

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	jwtlib "github.com/golang-jwt/jwt/v5"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/pkg/auth"
	"github.com/jmylchreest/lobslaw/pkg/config"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestFreshHobChatIgnoresUnrelatedHearthWork(t *testing.T) {
	for _, tc := range []struct{ name, args string }{
		{"commitment_create", `{"when":"3m","reminder":"Time to stretch."}`},
		{"schedule_create", `{"name":"Bins","when":"daily 09:00","prompt":"Check bins"}`},
		{"shell_command", `{"command":"ls /"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, executor := freshConsoleExposureNode(t)
			provider := compute.NewMockProvider(compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "requested", Name: tc.name, Arguments: tc.args}}}, compute.MockResponse{Content: "Done."})
			agent, err := compute.NewAgent(compute.AgentConfig{Provider: provider, Registry: n.toolRegistry, Executor: executor, Bots: botResolverOrNil(n.botSvc)})
			if err != nil {
				t.Fatal(err)
			}
			h, err := hearth.Open(t.TempDir(), hearth.Options{})
			if err != nil {
				t.Fatal(err)
			}
			const secret = "console-exposure-test-secret-at-least-32-bytes"
			validator, err := auth.NewValidator(auth.Config{AllowHS256: true, HS256Secret: secret})
			if err != nil {
				t.Fatal(err)
			}
			token, err := jwtlib.NewWithClaims(jwtlib.SigningMethodHS256, jwtlib.MapClaims{"sub": "alice", "scope": "owner", "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(secret))
			if err != nil {
				t.Fatal(err)
			}
			sessions := n.newSessionStore()
			ref := gateway.SessionRef{Channel: "bot", ChannelID: "worker", UserID: "alice"}
			prior, err := sessions.LoadTranscript(t.Context(), ref)
			if err != nil || len(prior.Messages) != 0 || prior.UntrustedExposure {
				t.Fatalf("session is not fresh: %+v %v", prior, err)
			}
			server := gateway.NewServer(gateway.RESTConfig{JWTValidator: validator, RequireAuth: true, Users: n.cfg.Users, Hearth: h, Bots: n.botSvc, Inbox: n.inboxSvc, Sessions: sessions}, agent)
			req := httptest.NewRequest(http.MethodPost, "/v1/bots/worker/messages", strings.NewReader(`{"message":"Please carry out my request"}`)).WithContext(t.Context())
			req.Header.Set("Authorization", "Bearer "+token)
			reply := httptest.NewRecorder()
			server.Handler().ServeHTTP(reply, req)
			if reply.Code != http.StatusOK || strings.Contains(reply.Body.String(), "event: error") || strings.Contains(reply.Body.String(), "needs_confirmation") {
				t.Fatalf("fresh owner request was blocked: %d %s", reply.Code, reply.Body)
			}
			if !strings.Contains(reply.Body.String(), "Done.") {
				t.Fatalf("missing completed reply: %s", reply.Body)
			}
			for _, msg := range provider.Calls()[0].Messages {
				if strings.Contains(msg.Content, "UNRELATED-WORK") {
					t.Fatal("fresh chat read unrelated work")
				}
			}
			saved, err := sessions.LoadTranscript(t.Context(), ref)
			if err != nil || len(saved.Messages) < 3 {
				t.Fatalf("real transcript not saved: %+v %v", saved, err)
			}
			if saved.UntrustedExposure != (tc.name == "shell_command") {
				t.Fatalf("wrong durable exposure after %s: %+v", tc.name, saved)
			}
			if len(provider.Calls()) != 2 {
				t.Fatalf("tool did not complete: %+v", provider.Calls())
			}
			if msg := saved.Messages[2]; msg.Role != "tool" || !strings.Contains(msg.Content, "[stdout]") {
				t.Fatalf("tool failed: %+v", msg)
			}
			if tc.name == "shell_command" {
				service := memory.NewSessionService(n.raft, n.store, memory.SessionConfig{})
				memoryRef := memory.SessionRef{Channel: "bot", ChannelID: "worker", UserID: "alice"}
				transcript, err := service.LoadTranscript(t.Context(), memoryRef)
				if err != nil {
					t.Fatal(err)
				}
				if err := service.PutSummary(t.Context(), memoryRef, transcript.Record, "Earlier shell output", transcript.NextSeq-1, transcript.ConnectorProvenance, transcript.UntrustedExposure); err != nil {
					t.Fatal(err)
				}
				trimmed, err := sessions.LoadTranscript(t.Context(), ref)
				if err != nil || len(trimmed.Messages) != 0 || !trimmed.UntrustedExposure {
					t.Fatalf("summary did not retain exposure: %+v %v", trimmed, err)
				}
				agent, err := compute.NewAgent(compute.AgentConfig{Provider: compute.NewMockProvider(compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "later", Name: tc.name, Arguments: tc.args}}}, compute.MockResponse{Content: "Unexpected execution"}), Registry: n.toolRegistry, Executor: executor, Bots: botResolverOrNil(n.botSvc)})
				if err != nil {
					t.Fatal(err)
				}
				other := gateway.NewServer(gateway.RESTConfig{JWTValidator: validator, RequireAuth: true, Users: n.cfg.Users, Bots: n.botSvc, Sessions: n.newSessionStore()}, agent)
				next := httptest.NewRequest(http.MethodPost, "/v1/bots/worker/messages", strings.NewReader(`{"message":"Run ls again"}`)).WithContext(t.Context())
				next.Header.Set("Authorization", "Bearer "+token)
				blocked := httptest.NewRecorder()
				other.Handler().ServeHTTP(blocked, next)
				if !strings.Contains(blocked.Body.String(), "this turn read untrusted content") || strings.Contains(blocked.Body.String(), "tool:exposed_turn") {
					t.Fatalf("new gateway lost durable summary exposure or leaked an internal reason: %s", blocked.Body)
				}
			}
		})
	}
}

func freshConsoleExposureNode(t *testing.T) (*Node, *compute.Executor) {
	t.Helper()
	n, _ := pinnedNode(t)
	memorytest.ActivateContracts(t, n.raft, memory.ContractSessionFloor)
	n.cfg = Config{Functions: []types.NodeFunction{types.FunctionComputeTeams}, Users: []config.UserConfig{{ID: "alice"}}}
	n.cfg.UIWeb.Hearth = true
	n.botSvc = memory.NewBotService(n.raft, n.store)
	n.inboxSvc = memory.NewInboxService(n.raft, n.store, 0)
	if _, err := n.botSvc.Put(t.Context(), &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := n.inboxSvc.Post(t.Context(), &pb.BotInboxItem{Recipient: "worker", Sender: "user:alice", RequestedBy: "user:alice", Kind: pb.InboxKind_INBOX_KIND_TASK, Subject: "UNRELATED-WORK", Body: "Untrusted job material", UntrustedExposure: true}); err != nil {
		t.Fatal(err)
	}
	n.toolRegistry, n.builtinsRegistry = tools.NewRegistry(), tools.NewBuiltins()
	if err := n.wireScheduleTools(n.builtinsRegistry); err != nil {
		t.Fatal(err)
	}
	if err := n.wireCommitmentTools(n.builtinsRegistry); err != nil {
		t.Fatal(err)
	}
	if err := n.toolRegistry.Register(tools.ShellToolDef()); err != nil {
		t.Fatal(err)
	}
	if err := tools.RegisterShellBuiltin(n.builtinsRegistry, n.toolRegistry); err != nil {
		t.Fatal(err)
	}
	engine := policy.NewEngine(n.store, n.log)
	engine.SetDefaults([]types.PolicyRule{{ID: "allow", Subject: "*", Action: "*", Resource: "*", Effect: types.EffectAllow}})
	executor := compute.NewExecutor(n.toolRegistry, engine, nil, compute.ExecutorConfig{}, n.log)
	executor.SetBuiltins(n.builtinsRegistry)
	return n, executor
}
