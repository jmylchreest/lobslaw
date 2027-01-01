package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func promptNoticeHandler(t *testing.T, reg Prompts, bots BotAPI) (*TelegramHandler, *[]tgAPICall) {
	t.Helper()
	var calls []tgAPICall
	client := &http.Client{Transport: decisionRoundTrip(func(r *http.Request) (*http.Response, error) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, tgAPICall{Method: r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:], Body: body})
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":{"message_id":7}}`)), Header: make(http.Header)}, nil
	})}
	h, err := NewTelegramHandler(TelegramConfig{
		BotToken: "123:test", Mode: TelegramModePoll, HTTPClient: client,
		Prompts: reg, Bots: bots, ChannelState: &noticeStateStore{}, NotificationRecipients: map[int64]string{42: "user:alice"},
	}, &captureRunner{})
	if err != nil {
		t.Fatal(err)
	}
	return h, &calls
}

func TestTelegramPromptNoticeNamesTheActionAndExplainsExposure(t *testing.T) {
	for _, test := range []struct {
		name, action, resource, reason, want string
	}{
		{"reminder", "tool:exposed_turn", "commitment_create", "this turn read untrusted content from fetch_url", "Bracken wants to set a reminder.\nIt read a web page first (fetch_url), so it’s checking with you."},
		{"schedule", "tool:exposed_turn", "schedule_create", "this turn holds private data and read untrusted content", "Bracken wants to set up a schedule.\nIt has private information and read outside content, so it’s checking with you."},
		{"unknown tool", "tool:exec", "custom_publish", "this turn read untrusted content from custom_reader", "Bracken wants to custom publish.\nIt read outside content first (custom_reader), so it’s checking with you."},
		{"target", "tool:write_file", "/tmp/report.txt", "Owner approval required", "Bracken wants to write a file.\nOwner approval required\nFor: /tmp/report.txt"},
		{"budget", "", "", "budget exceeded on spend", "Bracken wants to continue this task.\nIt reached its spending limit, so it’s checking before continuing."},
	} {
		t.Run(test.name, func(t *testing.T) {
			reg := NewPromptRegistry()
			p, err := reg.Create(NewPrompt{TurnID: "turn", Channel: botChannel, SessionID: "bracken", RaisedFor: "alice", Action: test.action, Resource: test.resource, Reason: test.reason})
			if err != nil {
				t.Fatal(err)
			}
			h, calls := promptNoticeHandler(t, reg, &memBots{recs: map[string]*pb.BotRecord{"bracken": {Id: "bracken", Owner: "user:alice", DisplayName: "Bracken"}}})
			if err := h.dispatchPromptDecisions(t.Context(), 42, "user:alice"); err != nil {
				t.Fatal(err)
			}
			if len(*calls) != 1 || (*calls)[0].Method != "sendMessage" || (*calls)[0].Body["text"] != test.want {
				t.Fatalf("approval notice: %+v, want %q", *calls, test.want)
			}
			raw, err := json.Marshal((*calls)[0].Body["reply_markup"])
			if err != nil || !strings.Contains(string(raw), "decision:approve:"+p.ID) || !strings.Contains(string(raw), "decision:deny:"+p.ID) {
				t.Fatalf("approval buttons lost: %s, %v", raw, err)
			}
		})
	}
}

func TestTelegramPromptNameUsesOnlyTheOwnersBot(t *testing.T) {
	for _, test := range []struct {
		name, owner, display string
		want                 string
	}{
		{"owned", "user:alice", "Bracken", "Bracken"},
		{"other owner", "user:bob", "Private bot name", "Your assistant"},
		{"no display name", "user:alice", "", "Your assistant"},
	} {
		t.Run(test.name, func(t *testing.T) {
			h, _ := promptNoticeHandler(t, NewPromptRegistry(), &memBots{recs: map[string]*pb.BotRecord{"worker": {Id: "worker", Owner: test.owner, DisplayName: test.display}}})
			p := &Prompt{Channel: "telegram", RaisedFor: "alice", Action: "tool:exposed_turn", Resource: "commitment_create", Continuation: &Continuation{Request: turn.Request{BotID: "worker"}}}
			if got := h.promptDecisionText(t.Context(), p); got != test.want+" wants to set a reminder." {
				t.Fatalf("approval name: %q", got)
			}
		})
	}
}

func TestTelegramWithdrawnPromptExplainsItsOutcome(t *testing.T) {
	for _, test := range []struct {
		name string
		end  func(Prompts, *Prompt) error
		want string
	}{
		{"approved", func(reg Prompts, p *Prompt) error { return reg.Resolve(p.ID, PromptApproved, PromptScopeOnce) }, "Approved"},
		{"denied", func(reg Prompts, p *Prompt) error { return reg.Resolve(p.ID, PromptDenied, PromptScopeOnce) }, "Denied"},
		{"stopped", func(reg Prompts, p *Prompt) error { return reg.ExpireTurn(p.Channel, p.SessionID, p.TurnID) }, "Expired"},
		{"expired", func(reg Prompts, p *Prompt) error { time.Sleep(time.Until(p.ExpiresAt) + time.Second); return nil }, "Expired"},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				reg := NewPromptRegistry()
				p, err := reg.Create(NewPrompt{TurnID: "turn", Channel: botChannel, SessionID: "bracken", RaisedFor: "alice", TTL: time.Minute})
				if err != nil {
					t.Fatal(err)
				}
				h, calls := promptNoticeHandler(t, reg, nil)
				if err := h.dispatchPromptDecisions(t.Context(), 42, "user:alice"); err != nil {
					t.Fatal(err)
				}
				if err := test.end(reg, p); err != nil {
					t.Fatal(err)
				}
				for range 2 {
					if err := h.dispatchPromptDecisions(t.Context(), 42, "user:alice"); err != nil {
						t.Fatal(err)
					}
				}
				if len(*calls) != 2 || (*calls)[1].Method != "editMessageText" || (*calls)[1].Body["text"] != test.want {
					t.Fatalf("withdrawal: %+v, want %q", *calls, test.want)
				}
				raw, err := json.Marshal((*calls)[1].Body["reply_markup"])
				if err != nil || string(raw) != `{"inline_keyboard":[]}` {
					t.Fatalf("withdrawal left buttons: %s, %v", raw, err)
				}
			})
		})
	}
}

func TestTelegramWithdrawnMissingPromptKeepsGenericText(t *testing.T) {
	reg := NewPromptRegistry()
	h, calls := promptNoticeHandler(t, reg, nil)
	state := &telegramTaskNoticeState{Owner: "user:alice", Decisions: map[string]telegramTaskNotice{"prompt:removed": {MessageID: 7}}}
	errs, err := h.withdrawPromptDecisions(t.Context(), 42, nil, state)
	if err != nil || len(errs) != 0 || len(*calls) != 1 || !strings.HasPrefix((*calls)[0].Body["text"].(string), "This approval is no longer waiting.") {
		t.Fatalf("missing prompt withdrawal: %+v, %v, %v", *calls, errs, err)
	}
}

func TestTelegramGitHubApprovalUsesStructuredPreview(t *testing.T) {
	t.Parallel()
	h, _ := promptNoticeHandler(t, NewPromptRegistry(), &memBots{recs: map[string]*pb.BotRecord{"reviewer": {Id: "reviewer", Owner: "user:alice", DisplayName: "Code Reviewer"}}})
	p := &Prompt{Channel: botChannel, SessionID: "reviewer", RaisedFor: "alice", Action: "github:review", Resource: "alice/repo#863 sha256:binding", Reason: "old argument dump", Preview: &pb.ApprovalPreview{Label: "review", Target: "alice/repo #863", Body: "Exact review.\nSecond line.", Fields: []*pb.ApprovalField{{Label: "Review event", Value: "REQUEST_CHANGES"}}}}
	want := "Code Reviewer wants to review alice/repo #863\n> Exact review.\n> Second line.\nReview event: REQUEST_CHANGES"
	if got := h.promptDecisionText(t.Context(), p); got != want {
		t.Fatalf("approval text = %q, want %q", got, want)
	}
}
