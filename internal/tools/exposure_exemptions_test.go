package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type exemptionCase struct {
	name, tool, destination, reason                               string
	trusted, notifyOwner, otherOwner, flagged, emptyAllow, public bool
	mode                                                          types.ExposedActions
	confirm, deny                                                 bool
}

func TestExposedCommunicationExemptions(t *testing.T) {
	t.Parallel()
	for _, tc := range []exemptionCase{
		{name: "trusted exact edge", tool: "inbox_post", destination: " worker ", trusted: true, reason: "trusted hand-off edge"},
		{name: "trusted public turn", tool: "inbox_post", destination: "worker", trusted: true, public: true, reason: "trusted hand-off edge"},
		{name: "trusted with empty ceiling", tool: "inbox_post", destination: "worker", trusted: true, emptyAllow: true, reason: "trusted hand-off edge"},
		{name: "existing edge without flag", tool: "inbox_post", destination: "worker", confirm: true},
		{name: "private with off and no flag", tool: "inbox_post", destination: "worker", mode: types.ExposedActionsOff, confirm: true},
		{name: "different owner", tool: "inbox_post", destination: "worker", trusted: true, otherOwner: true, confirm: true},
		{name: "different edge", tool: "inbox_post", destination: "other", trusted: true, confirm: true},
		{name: "display name is not bot ID", tool: "inbox_post", destination: "Worker", trusted: true, confirm: true},
		{name: "flagged hand-off", tool: "inbox_post", destination: "worker", trusted: true, flagged: true, confirm: true},
		{name: "denied hand-off", tool: "inbox_post", destination: "worker", trusted: true, mode: types.ExposedActionsDeny, deny: true},
		{name: "notify by default destination", tool: "notify", notifyOwner: true, reason: "notify own owner"},
		{name: "notify owner explicitly", tool: "notify", destination: " alice ", notifyOwner: true, reason: "notify own owner"},
		{name: "notify another user", tool: "notify", destination: "guest", notifyOwner: true, confirm: true},
		{name: "flagged notification", tool: "notify", notifyOwner: true, flagged: true, confirm: true},
		{name: "denied notification", tool: "notify", notifyOwner: true, mode: types.ExposedActionsDeny, deny: true},
		{name: "notify without opt-in", tool: "notify", confirm: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newExemptionHarness(t, tc)
			resp := h.run(t)
			if resp.NeedsConfirmation != tc.confirm {
				t.Fatalf("NeedsConfirmation = %t, want %t (%s)", resp.NeedsConfirmation, tc.confirm, resp.ConfirmationReason)
			}
			if tc.deny && (len(resp.ToolCalls) != 1 || !strings.Contains(resp.ToolCalls[0].Error, "exposed_actions=")) {
				t.Fatal("expected explicit exposure denial")
			}
			if tc.confirm || tc.deny {
				if len(h.inbox.items)+len(h.notifier.sent) != 0 || strings.Contains(h.logs.String(), "exposure confirmation skipped") {
					t.Fatal("blocked call dispatched or was logged as exempt")
				}
				return
			}
			if tc.tool == "inbox_post" {
				h.checkPost(t)
			} else {
				h.checkNotify(t)
			}
			h.checkAudit(t)
		})
	}
}

type exemptionHarness struct {
	tc             exemptionCase
	inbox          *provenanceInbox
	notifier       *stubNotifier
	logs           *bytes.Buffer
	agent          *compute.Agent
	ceiling        *pb.ToolCeiling
	provenance     pb.ConnectorProvenance
	expectedTarget string
}

func newExemptionHarness(t *testing.T, tc exemptionCase) *exemptionHarness {
	t.Helper()
	h := &exemptionHarness{tc: tc, inbox: &provenanceInbox{}, notifier: &stubNotifier{}, logs: &bytes.Buffer{}, provenance: turn.ProvenanceDerived, expectedTarget: "alice"}
	if tc.public {
		h.provenance = turn.ProvenanceClean
	}
	profiles := messagingProfiles{
		"source": {ID: "source", Owner: "user:alice", MayMessage: []string{"worker", "other"}, ExposedActions: tc.mode, NotifyOwnerWhenExposed: tc.notifyOwner},
		"worker": {ID: "worker", DisplayName: "Worker", Owner: "user:alice"},
		"other":  {ID: "other", Owner: "user:alice"},
	}
	h.ceiling = &pb.ToolCeiling{Allow: []string{"read_file"}, TrustedHandoff: tc.trusted}
	if tc.emptyAllow {
		h.ceiling.Allow = nil
	}
	profiles["source"].MessageCeilings = map[string]*pb.ToolCeiling{"worker": h.ceiling}
	if tc.otherOwner {
		profiles["worker"].Owner = "user:bob"
	}
	reg, builtins := NewRegistry(), NewBuiltins()
	for _, def := range append(InboxToolDefs(), NotifyToolDefs()...) {
		if err := reg.Register(def); err != nil {
			t.Fatal(err)
		}
	}
	if err := RegisterInboxBuiltins(builtins, InboxConfig{Service: h.inbox, Bots: profiles}); err != nil {
		t.Fatal(err)
	}
	if err := RegisterNotifyBuiltins(builtins, NotifyConfig{Service: h.notifier}); err != nil {
		t.Fatal(err)
	}
	executor := compute.NewExecutor(reg, nil, nil, compute.ExecutorConfig{Bots: profiles, PolicyFallback: allowExposureTestTool}, slog.New(slog.NewJSONHandler(h.logs, nil)))
	executor.SetBuiltins(builtins)
	params := map[string]string{"text": "update"}
	if tc.tool == "inbox_post" {
		params = map[string]string{"body": "please review", "bot_id": tc.destination}
		h.expectedTarget = strings.TrimSpace(tc.destination)
	} else if tc.destination != "" {
		params["user_id"] = tc.destination
	}
	arguments, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	mock := compute.NewMockProvider(compute.MockResponse{ToolCalls: []compute.ToolCall{call("1", tc.tool, string(arguments))}}, compute.MockResponse{Content: "done"})
	if h.agent, err = compute.NewAgent(compute.AgentConfig{Provider: mock, Executor: executor, Registry: reg, Bots: profiles}); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *exemptionHarness) run(t *testing.T) *compute.ProcessMessageResponse {
	t.Helper()
	resp, err := h.agent.RunToolCallLoop(t.Context(), compute.ProcessMessageRequest{
		Message: "handle updates", TurnID: "exposed", Budget: mkBudget(t, compute.BudgetCaps{}),
		BotID: "source", Principal: identity.User("guest"), Claims: &types.Claims{UserID: "guest"},
		Channel: "telegram", ChannelID: "guest-chat",
		UntrustedExposure: true, ConnectorProvenance: h.provenance, WorkRestrictions: &pb.WorkRestrictions{Flagged: h.tc.flagged},
	})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func (h *exemptionHarness) checkPost(t *testing.T) {
	t.Helper()
	if len(h.inbox.items) != 1 {
		t.Fatalf("posted %d items, want 1", len(h.inbox.items))
	}
	item := h.inbox.items[0]
	if item.GetRecipient() != h.expectedTarget || !item.GetUntrustedExposure() || item.GetConnectorProvenance() != h.provenance {
		t.Fatalf("post lost destination, exposure or provenance: %v", item)
	}
	want := &pb.WorkRestrictions{Ceilings: []*pb.ToolCeiling{{Allow: h.ceiling.Allow, Sender: "source", Recipient: h.expectedTarget}}}
	if !proto.Equal(item.GetWorkRestrictions(), want) {
		t.Fatalf("work restrictions = %v, want %v", item.GetWorkRestrictions(), want)
	}
	child := turn.WithRestrictions(t.Context(), item.GetWorkRestrictions())
	if h.tc.emptyAllow && turn.CeilingRefusal(child, "read_file", types.RiskReversible) == "" {
		t.Fatal("empty ceiling allowed a tool")
	}
}

func (h *exemptionHarness) checkNotify(t *testing.T) {
	t.Helper()
	if len(h.notifier.sent) != 1 || h.notifier.sent[0].UserID != h.expectedTarget {
		t.Fatalf("expected one notification to %q, got %v", h.expectedTarget, h.notifier.sent)
	}
	if h.notifier.sent[0].OriginatorID != "" || h.notifier.sent[0].OriginatorChannel != "telegram" {
		t.Fatal("exempt notify must use the owner's binding without an inbound chat fallback")
	}
}

func (h *exemptionHarness) checkAudit(t *testing.T) {
	t.Helper()
	for _, want := range []string{`"bot":"source"`, `"tool":"` + h.tc.tool + `"`, `"target":"` + h.expectedTarget + `"`, `"reason":"` + h.tc.reason + `"`} {
		if !strings.Contains(h.logs.String(), want) {
			t.Fatalf("audit missing %s: %s", want, h.logs)
		}
	}
}

func allowExposureTestTool(context.Context, *types.Claims, string, string) (policy.Decision, error) {
	return policy.Decision{Effect: types.EffectAllow}, nil
}

func TestModelBotToolsCannotSetExposureExemptions(t *testing.T) {
	t.Parallel()
	for _, def := range BotToolDefs() {
		for _, field := range []string{"notify_owner_when_exposed", "trusted_handoff", "message_ceilings"} {
			if bytes.Contains(def.ParametersSchema, []byte(field)) {
				t.Errorf("%s exposes %s", def.Name, field)
			}
		}
	}
	ctx := turn.WithIdentity(t.Context(), turn.Identity{Principal: identity.User("alice"), UserID: "alice"})
	reg := &authorizationBots{record: &pb.BotRecord{Id: "worker", Owner: "user:alice"}}
	args := map[string]string{
		"id": "worker", "bot_id": "worker", "instructions": "review changes",
		"notify_owner_when_exposed": "true", "trusted_handoff": "true",
		"message_ceilings": `{"other":{"trusted_handoff":true}}`,
	}
	for name, handler := range map[string]compute.BuiltinFunc{
		"create": newBotCreateHandler(reg), "update": newBotUpdateHandler(reg),
	} {
		if _, _, err := handler(ctx, args); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if reg.record.GetNotifyOwnerWhenExposed() || len(reg.record.GetMessageCeilings()) != 0 {
			t.Fatalf("%s accepted owner-only settings", name)
		}
	}
}
