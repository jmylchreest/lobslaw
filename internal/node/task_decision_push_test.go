package node

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/egress"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/notify"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type taskDecisionTransport func(*http.Request) (*http.Response, error)

func (f taskDecisionTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type taskDecisionEgress struct {
	egress.Client
	client *http.Client
}

func (p taskDecisionEgress) HTTPClient() *http.Client { return p.client }
func (p taskDecisionEgress) For(string) egress.Client { return p }

func TestScheduledTaskApprovalPushOwner(t *testing.T) {
	n, _, _ := newAudienceHandoffNode(t, "resume_approval")
	n.cfg.Users[0].Channels = []config.UserChannelAddrConfig{{Type: "telegram", Address: "1"}}
	n.cfg.ChannelSecretResolver = func(string) (string, error) { return "123:test", nil }
	prompts, err := memory.NewPromptStore(memory.PromptStoreConfig{Raft: n.raft, Store: n.store})
	if err != nil {
		t.Fatal(err)
	}
	n.promptRegistry = gateway.NewRaftPrompts(prompts, n.cfg.NodeID, turn.BudgetCaps{})
	var sent []string
	edits := 0
	transport := taskDecisionTransport(func(r *http.Request) (*http.Response, error) {
		var body struct {
			Text   string `json:"text"`
			Chat   int64  `json:"chat_id"`
			Markup struct {
				Buttons [][]map[string]string `json:"inline_keyboard"`
			} `json:"reply_markup"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.Chat != 1 {
			t.Fatalf("decision sent to another owner: %d", body.Chat)
		}
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			sent = append(sent, body.Text)
			if len(body.Markup.Buttons) != 1 || len(body.Markup.Buttons[0]) != 2 {
				t.Fatalf("missing buttons: %+v", body)
			}
		} else if strings.HasSuffix(r.URL.Path, "/editMessageText") {
			edits++
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":{"message_id":12}}`)), Header: make(http.Header)}, nil
	})
	egress.SetActiveProvider(taskDecisionEgress{client: &http.Client{Transport: transport}})
	t.Cleanup(func() { egress.SetActiveProvider(nil) })
	h, err := n.buildTelegramHandler(config.GatewayChannelConfig{Mode: "poll", BotTokenRef: "test"}, n.agent)
	if err != nil {
		t.Fatal(err)
	}
	n.telegramHandler = h
	routine := &pb.ScheduledTaskRecord{Id: "routine", Name: "Untrusted routine title", Owner: "bot:worker", NextRun: timestamppb.Now(), Params: map[string]string{"prompt": "Untrusted routine body", "requested_by": "user:alice", "roles": "[]", "notify_on": "never"}}
	if err := n.dispatchBotSchedule(t.Context(), routine); err != nil {
		t.Fatal(err)
	}
	if err := n.drainOneInboxItem(t.Context(), "worker"); err != nil {
		t.Fatal(err)
	}
	item, err := n.inboxSvc.Get(t.Context(), "worker", routine.Params["last_item_id"])
	if err != nil {
		t.Fatal(err)
	}
	list, err := n.taskApprovalAPI().ListTaskApproval(t.Context(), &pb.ListTaskApprovalRequest{Owner: "user:alice"})
	if err != nil || len(list.GetRecords()) != 1 || list.Records[0].Id != item.TaskId || list.Records[0].State != pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING {
		t.Fatalf("routine hidden from owner approvals: %v %v", list, err)
	}
	foreign, err := n.taskApprovalAPI().ListTaskApproval(t.Context(), &pb.ListTaskApprovalRequest{Owner: "user:bob"})
	if err != nil || len(foreign.GetRecords()) != 0 {
		t.Fatalf("routine exposed to another owner: %v %v", foreign, err)
	}
	source := func(context.Context, string) ([]notify.Event, error) {
		t.Fatal("routine notifications are disabled")
		return nil, nil
	}
	for range 2 {
		if err := h.DispatchNotifications(t.Context(), source); err != nil {
			t.Fatal(err)
		}
	}
	if len(sent) != 1 {
		t.Fatalf("routine did not push one decision: %v", sent)
	}
	if strings.Contains(sent[0], "Untrusted routine") {
		t.Fatal("push included routine content")
	}
	task := list.Records[0]
	if _, err := n.taskApprovalAPI().DecideTaskApproval(t.Context(), &pb.DecideTaskApprovalRequest{Id: task.Id, Owner: task.Owner, Revision: task.Revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_DENY}); err != nil {
		t.Fatal(err)
	}
	if err := h.DispatchNotifications(t.Context(), source); err != nil {
		t.Fatal(err)
	}
	if edits != 1 {
		t.Fatalf("console decision did not withdraw Telegram buttons: %d edits", edits)
	}
}

func TestTaskFollowupUnusableTelegramBindingsDoNotFailStartup(t *testing.T) {
	n, _, _ := newAudienceHandoffNode(t, "resume_approval")
	n.cfg.ChannelSecretResolver = func(string) (string, error) { return "123:test", nil }
	for _, address := range []string{"-100123", "username"} {
		n.cfg.Users[0].Channels = []config.UserChannelAddrConfig{{Type: "telegram", Address: address}}
		if _, err := n.buildTelegramHandler(config.GatewayChannelConfig{Mode: "poll", BotTokenRef: "test"}, n.agent); err != nil {
			t.Errorf("binding %q blocked startup: %v", address, err)
		}
	}
}

func TestTaskFollowupNotifyNonOwnerNeverWaits(t *testing.T) {
	n, _, _ := newAudienceHandoffNode(t, "initial")
	if err := tools.RegisterNotifyBuiltins(n.builtinsRegistry, tools.NotifyConfig{Service: botNotifier{n: n}}); err != nil {
		t.Fatal(err)
	}
	for _, def := range tools.NotifyToolDefs() {
		if err := n.toolRegistry.Register(def); err != nil {
			t.Fatal(err)
		}
	}
	n.policyEngine.SetDefaults([]types.PolicyRule{{ID: "confirm", Subject: "*", Action: "tool:exec", Resource: "notify", Effect: types.EffectRequireConfirmation}})
	provider := compute.NewMockProvider(compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "bad-recipient", Name: "notify", Arguments: `{"user_id":"bob","text":"secret"}`}}}, compute.MockResponse{Content: "Recipient refused."})
	// The real node dispatcher and notifier perform the ownership check before policy confirmation.
	executor := compute.NewExecutor(n.toolRegistry, n.policyEngine, nil, compute.ExecutorConfig{}, n.log)
	executor.SetBuiltins(n.builtinsRegistry)
	agent, err := compute.NewAgent(compute.AgentConfig{Provider: provider, Executor: executor, Registry: n.toolRegistry, Bots: botResolverOrNil(n.botSvc)})
	if err != nil {
		t.Fatal(err)
	}
	n.agent = agent
	item, err := n.inboxSvc.Post(t.Context(), &pb.BotInboxItem{Recipient: "worker", RequestedBy: "user:alice", Sender: "user:alice", TaskClaims: &pb.Claims{UserId: "alice"}, Kind: pb.InboxKind_INBOX_KIND_TASK, Subject: "Send a message", Body: "Send a message"})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.drainOneInboxItem(t.Context(), "worker"); err != nil {
		t.Fatal(err)
	}
	result, err := n.inboxSvc.Get(t.Context(), "worker", item.Id)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status == pb.InboxStatus_INBOX_STATUS_WAITING {
		t.Fatal("non-owner notify created a waiting task")
	}
	list, err := n.taskApprovalAPI().ListTaskApproval(t.Context(), &pb.ListTaskApprovalRequest{Owner: "user:alice"})
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range list.Records {
		if task.State == pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING {
			t.Fatal("refused notify is waiting for approval")
		}
	}
	if len(provider.Calls()) != 2 {
		t.Fatalf("model did not receive refusal: %d calls", len(provider.Calls()))
	}
	refused := false
	for _, message := range provider.Calls()[1].Messages {
		if message.Role == "tool" && strings.Contains(message.Content, "notify: bot may only notify its owner") {
			refused = true
		}
	}
	if !refused {
		t.Fatal("model did not receive the recipient validation error")
	}

}

func TestTaskDecisionTelegramBindingModes(t *testing.T) {
	n, _, _ := newAudienceHandoffNode(t, "resume_approval")
	n.cfg.UIWeb.PublicURL = "http://127.0.0.1:8443"
	prompts, err := memory.NewPromptStore(memory.PromptStoreConfig{Raft: n.raft, Store: n.store})
	if err != nil {
		t.Fatal(err)
	}
	n.promptRegistry = gateway.NewRaftPrompts(prompts, n.cfg.NodeID, turn.BudgetCaps{})
	n.cfg.ChannelSecretResolver = func(string) (string, error) { return "123:test", nil }
	for _, address := range []string{"username", "-1", "0", "1"} {
		for _, enabled := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/notify=%t", address, enabled), func(t *testing.T) {
				n.cfg.Users = []config.UserConfig{
					{ID: "alice", Channels: []config.UserChannelAddrConfig{{Type: "telegram", Address: address}}},
					{ID: "bob", Channels: []config.UserChannelAddrConfig{{Type: "telegram", Address: "2"}}},
				}
				h, err := n.buildTelegramHandler(config.GatewayChannelConfig{Mode: "poll", BotTokenRef: "test", NotifyTasks: enabled}, n.agent)
				if want := enabled && address != "1"; (err != nil) != want {
					t.Fatalf("binding %q notify=%t: %v", address, enabled, err)
				}
				if address == "1" && !h.TaskDecisionsEnabled() {
					t.Fatal("valid binding did not enable task decisions")
				}
			})
		}
	}
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("shared/notify=%t", enabled), func(t *testing.T) {
			n.cfg.Users = nil
			for _, owner := range []string{"alice", "bob", "carol"} {
				n.cfg.Users = append(n.cfg.Users, config.UserConfig{ID: owner, Channels: []config.UserChannelAddrConfig{{Type: "telegram", Address: "1"}}})
			}
			h, err := n.buildTelegramHandler(config.GatewayChannelConfig{Mode: "poll", BotTokenRef: "test", NotifyTasks: enabled}, n.agent)
			if (err != nil) != enabled {
				t.Fatalf("shared notify=%t: %v", enabled, err)
			}
			if !enabled && h.TaskDecisionsEnabled() {
				t.Fatal("ambiguous address retained as a decision recipient")
			}
		})
	}
}
