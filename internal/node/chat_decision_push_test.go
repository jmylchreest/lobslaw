package node

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	jwtlib "github.com/golang-jwt/jwt/v5"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/egress"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/notify"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/auth"
	"github.com/jmylchreest/lobslaw/pkg/config"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func chatDecisionGateway(t *testing.T, n *Node, h *hearth.Service) (*gateway.Server, string) {
	t.Helper()
	n.cfg.Functions = append(n.cfg.Functions, types.FunctionComputeTeams)
	const secret = "chat-decision-test-secret-at-least-32-bytes"
	validator, err := auth.NewValidator(auth.Config{AllowHS256: true, HS256Secret: secret})
	if err != nil {
		t.Fatal(err)
	}
	token, err := jwtlib.NewWithClaims(jwtlib.SigningMethodHS256, jwtlib.MapClaims{"sub": "alice", "scope": "owner", "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	return gateway.NewServer(gateway.RESTConfig{JWTValidator: validator, RequireAuth: true, Users: n.cfg.Users, Prompts: n.promptRegistry, ConfirmationTTL: 5 * time.Minute, Bots: n.teamBotsOrNil(), Inbox: n.teamInboxOrNil(), Hearth: h}, compute.Adapt(n.agent)), token
}

func TestWebChatApprovalPushesBoundOwnerTelegram(t *testing.T) {
	n, _, _ := newAudienceHandoffNode(t, "resume_approval")
	n.cfg.Users[0].Channels = []config.UserChannelAddrConfig{{Type: "telegram", Address: "1"}}
	n.cfg.ChannelSecretResolver = func(string) (string, error) { return "123:test", nil }
	store, err := memory.NewPromptStore(memory.PromptStoreConfig{Raft: n.raft, Store: n.store})
	if err != nil {
		t.Fatal(err)
	}
	n.promptRegistry = gateway.NewRaftPrompts(store, n.cfg.NodeID, turn.BudgetCaps{})
	sends := 0
	transport := taskDecisionTransport(func(r *http.Request) (*http.Response, error) {
		var body struct {
			Chat   int64 `json:"chat_id"`
			Markup struct {
				Buttons [][]map[string]string `json:"inline_keyboard"`
			} `json:"reply_markup"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			sends++
			if body.Chat != 1 || len(body.Markup.Buttons) != 1 || len(body.Markup.Buttons[0]) != 2 || body.Markup.Buttons[0][0]["text"] != "Approve" || body.Markup.Buttons[0][1]["text"] != "Deny" {
				t.Fatalf("owner decision missing working buttons: %+v", body)
			}
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":{"message_id":12}}`)), Header: make(http.Header)}, nil
	})
	egress.SetActiveProvider(taskDecisionEgress{client: &http.Client{Transport: transport}})
	t.Cleanup(func() { egress.SetActiveProvider(nil) })
	telegram, err := n.buildTelegramHandler(config.GatewayChannelConfig{Mode: "poll", BotTokenRef: "test", UserScopes: map[string]string{"1": "owner"}}, n.agent)
	if err != nil {
		t.Fatal(err)
	}
	gw, token := chatDecisionGateway(t, n, nil)
	req := httptest.NewRequest(http.MethodPost, "/v1/bots/worker/messages", strings.NewReader(`{"message":"write"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req = req.WithContext(t.Context())
	reply := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); gw.Handler().ServeHTTP(reply, req) }()
	var prompt *pb.PromptRecord
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		records, err := store.List()
		if err != nil {
			t.Fatal(err)
		}
		if len(records) > 0 {
			prompt = records[0]
			break
		}
	}
	if prompt == nil {
		t.Fatal("real web chat did not raise a confirmation")
	}
	t.Cleanup(func() { _ = n.promptRegistry.Resolve(prompt.Id, gateway.PromptDenied, gateway.PromptScopeOnce) })
	if prompt.RaisedFor != "alice" || prompt.Channel != "bot" {
		t.Fatalf("web chat owner lost: %v", prompt)
	}
	empty := func(context.Context, string) ([]notify.Event, error) {
		t.Fatal("ordinary task notices are disabled")
		return nil, nil
	}
	for range 2 {
		if err := telegram.DispatchNotifications(t.Context(), empty); err != nil {
			t.Fatal(err)
		}
	}
	if sends != 1 {
		t.Fatalf("web chat approval never pushed to bound owner (sends=%d)", sends)
	}
	answer := httptest.NewRequest(http.MethodPost, "/v1/prompts/"+prompt.Id+"/resolve", strings.NewReader(`{"approve":false}`))
	answer.Header.Set("Authorization", "Bearer "+token)
	result := httptest.NewRecorder()
	gw.Handler().ServeHTTP(result, answer)
	if result.Code != http.StatusOK {
		t.Fatalf("console answer failed: %d %s", result.Code, result.Body)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("answer did not clear waiting chat")
	}
	if !strings.Contains(reply.Body.String(), "You declined the approval") {
		t.Fatalf("chat did not receive denial: %s", reply.Body)
	}
}

func TestFreshWebChatDoesNotReadUnrelatedInboxWork(t *testing.T) {
	n, _, _ := newAudienceHandoffNode(t, "initial")
	h, err := hearth.Open(t.TempDir(), hearth.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.inboxSvc.Post(t.Context(), &pb.BotInboxItem{Recipient: "worker", RequestedBy: "user:alice", Sender: "bot:chief", Kind: pb.InboxKind_INBOX_KIND_TASK, Subject: "Unrelated earlier job", Body: "UNTRUSTED unrelated earlier work"}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	if err := n.toolRegistry.Register(&types.ToolDef{Name: "routine_action", Path: compute.BuiltinScheme + "routine_action", RiskTier: types.RiskCommunicating, OutputUntrusted: new(false)}); err != nil {
		t.Fatal(err)
	}
	if err := n.builtinsRegistry.Register("routine_action", func(context.Context, map[string]string) ([]byte, int, error) {
		calls++
		return []byte("created"), 0, nil
	}); err != nil {
		t.Fatal(err)
	}
	provider := compute.NewMockProvider(compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "action", Name: "routine_action", Arguments: `{}`}}}, compute.MockResponse{Content: "done"}, compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "next", Name: "routine_action", Arguments: `{}`}}}, compute.MockResponse{Content: "done again"})
	executor := compute.NewExecutor(n.toolRegistry, n.policyEngine, nil, compute.ExecutorConfig{}, n.log)
	executor.SetBuiltins(n.builtinsRegistry)
	n.agent, err = compute.NewAgent(compute.AgentConfig{Provider: provider, Registry: n.toolRegistry, Executor: executor, Bots: botResolverOrNil(n.botSvc)})
	if err != nil {
		t.Fatal(err)
	}
	gw, token := chatDecisionGateway(t, n, h)
	req := httptest.NewRequest(http.MethodPost, "/v1/bots/worker/messages", strings.NewReader(`{"message":"create a routine action"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	result := httptest.NewRecorder()
	gw.Handler().ServeHTTP(result, req.WithContext(t.Context()))
	if calls != 1 || strings.Contains(result.Body.String(), "untrusted content") {
		t.Fatalf("fresh owner request tainted by unrelated work: calls=%d %s", calls, result.Body)
	}
	second := httptest.NewRecorder()
	next := httptest.NewRequest(http.MethodPost, "/v1/bots/worker/messages", strings.NewReader(`{"message":"create another routine action"}`))
	next.Header.Set("Authorization", "Bearer "+token)
	gw.Handler().ServeHTTP(second, next.WithContext(t.Context()))
	if calls != 2 {
		t.Fatalf("later clean request read unrelated work: calls=%d %s", calls, second.Body)
	}
	for _, message := range provider.Calls()[0].Messages {
		if strings.Contains(message.Content, "Unrelated earlier job") {
			t.Fatal("unrelated inbox work entered fresh request")
		}
	}
}
