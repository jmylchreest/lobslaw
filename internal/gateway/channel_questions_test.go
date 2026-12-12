package gateway

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/turn"
)

func questionAgent(t *testing.T) (*compute.Agent, *compute.MockProvider) {
	t.Helper()
	p := compute.NewMockProvider(compute.MockResponse{ToolCalls: []compute.ToolCall{{Name: "ask_user", ID: "billing", Arguments: `{"question":"Which period?","options":["Monthly","Annual"]}`}}}, compute.MockResponse{Content: "Compared"})
	a, err := compute.NewAgent(compute.AgentConfig{Provider: p})
	if err != nil {
		t.Fatal(err)
	}
	return a, p
}

func checkQuestionAnswer(t *testing.T, p *compute.MockProvider, text string) {
	t.Helper()
	calls := p.Calls()
	if len(calls) != 2 {
		t.Fatalf("model calls=%d", len(calls))
	}
	msgs := calls[1].Messages
	last := msgs[len(msgs)-1]
	if last.Role != "tool" || last.ToolCallID != "billing" || !strings.Contains(last.Content, text) {
		t.Fatalf("answer: %+v", last)
	}
}

func checkQuestionHistory(t *testing.T, conv *conversationLog, q *channelQuestion) {
	t.Helper()
	messages := conv.Load(t.Context(), q.Session).Messages
	roles := []string{"user", "assistant", "tool", "assistant"}
	if len(messages) != len(roles) {
		t.Fatalf("history contains %d messages, want %d", len(messages), len(roles))
	}
	for i, m := range messages {
		if m.Role != roles[i] || m.TurnID != q.TurnID {
			t.Fatalf("unexpected message %d: %+v", i, m)
		}
	}
}

func TestTelegramChannelQuestion(t *testing.T) {
	for _, method := range []string{"button", "reply", "stop"} {
		t.Run(method, func(t *testing.T) {
			agent, p := questionAgent(t)
			cfg := TelegramConfig{QuestionDir: t.TempDir(), UnknownUserScope: "public"}
			h := newTGPromptHarness(t, agent, cfg)
			chat := tgChat{ID: 42, Type: "private"}
			from := &tgUser{ID: 42}
			ctx := t.Context()
			h.handler.handleMessage(ctx, &tgMessage{From: from, Chat: chat, MessageID: 10, Text: "Compare prices"})
			key := telegramQuestionKey(42, 987)
			q, err := h.handler.questions.find(key)
			if err != nil || q == nil {
				t.Fatalf("no checkpoint: %v, %+v", err, h.capturedCalls())
			}
			raw, err := os.ReadFile(h.handler.questions.path)
			if err != nil || strings.Contains(string(raw), "Compare prices") {
				t.Fatal("invalid encrypted checkpoint")
			}
			if len(h.handler.turns) != 0 {
				t.Fatal("slot held while parked")
			}
			var choice string
			for _, call := range h.capturedCalls() {
				if call.Method != "editMessageText" {
					continue
				}
				rows := call.Body["reply_markup"].(map[string]any)["inline_keyboard"].([]any)
				choice = rows[1].([]any)[0].(map[string]any)["callback_data"].(string)
			}
			if choice != q.action("1") || len(choice) > 64 {
				t.Fatalf("bad button: %s", choice)
			}
			h = newTGPromptHarness(t, agent, cfg)
			original := &tgMessage{Chat: chat, MessageID: 987}
			tap := func(id int64, data string) {
				h.handler.handleCallbackQuery(ctx, &tgCallbackQuery{ID: "tap", From: &tgUser{ID: id}, Message: original, Data: data})
			}
			tap(43, choice)
			tap(42, "ask:stale:1")
			if len(p.Calls()) != 1 {
				t.Fatal("foreign or stale callback resumed")
			}
			if method == "stop" {
				tap(42, q.action("stop"))
				tap(42, choice)
				if len(p.Calls()) != 1 {
					t.Fatal("stopped turn resumed")
				}
				return
			}
			want := "Annual"
			if method == "reply" {
				want = "Both in GBP"
				h.handler.handleMessage(ctx, &tgMessage{Chat: chat, From: from, MessageID: 988, ReplyToMessage: original, Text: want})
			}
			tap(42, choice)
			tap(42, choice)
			checkQuestionAnswer(t, p, want)
			checkQuestionHistory(t, h.handler.conv, q)
		})
	}
}

func TestSlackChannelQuestion(t *testing.T) {
	for _, method := range []string{"button", "thread", "stop"} {
		t.Run(method, func(t *testing.T) {
			agent, p := questionAgent(t)
			cfg := SlackConfig{AllowedChannels: []string{"*"}, UnknownUserScope: "public", QuestionDir: t.TempDir()}
			h := newSlackHarness(t, agent, cfg)
			ctx := t.Context()
			ev := dmEvent("Compare")
			h.h.handleEvent(ctx, ev)
			const ts = "1700000000.000001"
			q, err := h.h.questions.find(chatTurnKey(ev.Event.Channel, ts))
			if err != nil || q == nil {
				t.Fatalf("missing question: %v %v", err, h.posted())
			}
			updated := h.callsTo("chat.update")
			blocks := updated[len(updated)-1].Body["blocks"].([]any)
			choices := blocks[1].(map[string]any)["elements"].([]any)
			action := choices[0].(map[string]any)["action_id"].(string)
			if action != q.action("0") {
				t.Fatal("wrong action")
			}
			h = newSlackHarness(t, agent, cfg)
			tap := slackInteraction{Type: "block_actions", Team: slackTeamRef{ID: ev.TeamID}, Channel: slackChanRef{ID: ev.Event.Channel}, User: slackActor{ID: "other"}, Message: slackMsgRef{TS: ts}, Actions: []slackAction{{ActionID: action}}}
			h.h.handleInteraction(ctx, tap)
			tap.User.ID = ev.Event.User
			tap.Team.ID = "other"
			h.h.handleInteraction(ctx, tap)
			tap.Team.ID = ev.TeamID
			if len(p.Calls()) != 1 {
				t.Fatal("foreign callback resumed")
			}
			want := "Monthly"
			if method == "stop" {
				tap.Actions[0].ActionID = q.action("stop")
				h.h.handleInteraction(ctx, tap)
				tap.Actions[0].ActionID = action
				h.h.handleInteraction(ctx, tap)
				if len(p.Calls()) != 1 {
					t.Fatal("stopped turn resumed")
				}
				return
			}
			if method == "thread" {
				want = "Both including VAT"
				ev.Event.TS = "1700000000.000002"
				ev.Event.Text = want
				ev.Event.ThreadTS = ts
				h.h.handleEvent(ctx, ev)
			}
			h.h.handleInteraction(ctx, tap)
			h.h.handleInteraction(ctx, tap)
			checkQuestionAnswer(t, p, want)
			checkQuestionHistory(t, h.h.conv, q)
			if !slices.Contains(h.posted(), "Compared") {
				t.Fatalf("reply missing: %v", h.posted())
			}
		})
	}
}

func TestChannelQuestionMalformedCheckpoint(t *testing.T) {
	for _, raw := range [][]byte{nil, {0xff}, {0x0a, 0x01, 'q'}} {
		q := &channelQuestion{Continuation: raw}
		if _, err := q.restore(turn.BudgetCaps{}); err == nil {
			t.Fatal("accepted malformed checkpoint")
		}
	}
}

func TestChannelQuestionExpiryAndConcurrentClaims(t *testing.T) {
	agent, _ := questionAgent(t)
	dir := t.TempDir()
	open := func() *questionStore {
		s, err := openQuestions(dir, "slack", "secret", agent)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	a, b := open(), open()
	for _, expired := range []bool{true, false} {
		expires := time.Now().Add(time.Minute)
		key := "live"
		if expired {
			expires = time.Now().Add(-time.Minute)
			key = "expired"
		}
		if err := a.save(key, &channelQuestion{ID: key, TurnID: key, Expires: expires, Continuation: []byte{1}}); err != nil {
			t.Fatal(err)
		}
		results := make(chan bool, 2)
		for _, s := range []*questionStore{a, b} {
			go func() {
				won, err := s.consume(key, key)
				if err != nil {
					t.Error(err)
				}
				results <- won
			}()
		}
		first, second := <-results, <-results
		if first && second || (first || second) == expired {
			t.Fatal("unexpected claim result")
		}
	}
}

func TestChannelQuestionResetAndRevocation(t *testing.T) {
	agent, p := questionAgent(t)
	cfg := TelegramConfig{QuestionDir: t.TempDir(), UserIDScopes: map[int64]string{42: "owner"}, CommandAuthorizer: fakeAuthz{allow: true}}
	h := newTGPromptHarness(t, agent, cfg).handler
	msg := tgMessage{Chat: tgChat{ID: 42, Type: "private"}, From: &tgUser{ID: 42}, MessageID: 11, Text: "Compare"}
	ctx := t.Context()
	h.handleMessage(ctx, &msg)
	key := telegramQuestionKey(42, 987)
	q, err := h.questions.find(key)
	if err != nil || q == nil {
		t.Fatal("no question")
	}
	// Unrelated messages don't count. Neither does a reply to a different message.
	msg.MessageID++
	msg.Text = "yes"
	h.handleMessage(ctx, &msg)
	msg.ReplyToMessage = &tgMessage{MessageID: 777}
	h.handleMessage(ctx, &msg)
	msg.ReplyToMessage.MessageID = 987
	msg.Text = strings.Repeat("a", 2001)
	h.handleMessage(ctx, &msg)
	msg.Text = "Monthly"
	cfg.UserIDScopes[42] = "public"
	h.handleMessage(ctx, &msg)
	if len(p.Calls()) != 1 {
		t.Fatal("resumed without an authorized reply")
	}
	cfg.UserIDScopes[42] = "owner"
	reset := msg
	reset.ReplyToMessage = nil
	reset.Text = "/new"
	h.handleMessage(ctx, &reset)
	h.handleMessage(ctx, &msg)
	closed, err := h.questions.find(key)
	if err != nil || closed == nil || closed.Continuation != nil || len(p.Calls()) != 1 {
		t.Fatal("question survived /new")
	}
}

func TestChannelQuestionVisibility(t *testing.T) {
	for _, tc := range []struct {
		channel         string
		enabled, shared bool
	}{
		{"slack", false, false}, {"slack", true, true}, {"telegram", false, false}, {"telegram", true, true},
	} {
		provider := compute.NewMockProvider(compute.MockResponse{Content: "ok"})
		agent, err := compute.NewAgent(compute.AgentConfig{Provider: provider})
		if err != nil {
			t.Fatal(err)
		}
		dir := ""
		if tc.enabled {
			dir = t.TempDir()
		}
		if tc.channel == "slack" {
			ev := dmEvent("Hello")
			if tc.shared {
				ev.Event.Channel = "C1"
				ev.Event.ChannelType = "channel"
			}
			h := newSlackHarness(t, agent, SlackConfig{AllowedChannels: []string{"*"}, UnknownUserScope: "public", QuestionDir: dir})
			h.h.handleEvent(t.Context(), ev)
		} else {
			chat := tgChat{Type: "private", ID: 42}
			if tc.shared {
				chat = tgChat{Type: "group", ID: -100}
			}
			h := newTGPromptHarness(t, agent, TelegramConfig{UnknownUserScope: "public", QuestionDir: dir})
			h.handler.handleMessage(t.Context(), &tgMessage{From: &tgUser{ID: 42}, Chat: chat, MessageID: 1, Text: "Hello"})
		}
		calls := provider.Calls()
		if len(calls) != 1 || slices.ContainsFunc(calls[0].Tools, func(tool compute.Tool) bool { return tool.Name == "ask_user" }) {
			t.Fatalf("wrong tool visibility: %+v", tc)
		}
	}
}
