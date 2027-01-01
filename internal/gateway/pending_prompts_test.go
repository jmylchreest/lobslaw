package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/notify"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestWebChatDecisionListedAndAnsweredAcrossSurfaces(t *testing.T) {
	t.Parallel()
	reg := newRaftPrompts(t)
	runner := &approvalConsoleRunner{resumed: make(chan turn.Request, 1)}
	s := NewServer(RESTConfig{Prompts: reg, JWTValidator: webAuthValidator(t), Bots: &memBots{recs: map[string]*pb.BotRecord{"worker": {Id: "worker", Owner: "user:alice", Enabled: true}}}}, runner)
	raised := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- s.runBotChat(t.Context(), &types.Claims{UserID: "alice"}, "worker", "write", "", botChatJob{}, nil, func() (chatEmitter, error) {
			return func(event string, payload proto.Message) {
				if event == "needs_confirmation" {
					raised <- payload.(*pb.ConsoleConfirmation).PromptId
				}
			}, nil
		}, nil)
	}()
	var id string
	select {
	case id = <-raised:
	case <-time.After(testPromptRaftTimeout):
		t.Fatal("chat did not ask for approval")
	}
	t.Cleanup(func() { _ = reg.Resolve(id, PromptDenied, PromptScopeOnce) })
	for _, caller := range []string{"alice", "bob"} {
		req := httptest.NewRequest(http.MethodGet, "/v1/prompts/", nil)
		req.Header.Set("Authorization", "Bearer "+mintJWTWith(t, caller, nil))
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, req)
		var out struct {
			Prompts []struct {
				ID      string `json:"id"`
				Session string `json:"session_id"`
			} `json:"prompts"`
		}
		if w.Code != http.StatusOK {
			t.Fatalf("listing: %d %s", w.Code, w.Body)
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if caller == "bob" && len(out.Prompts) != 0 {
			t.Fatal("another owner saw the decision")
		}
		if caller == "alice" && (len(out.Prompts) != 1 || out.Prompts[0].ID != id || out.Prompts[0].Session != "worker") {
			t.Fatalf("waiting chat missing after reload: %s", w.Body)
		}
		if strings.Contains(w.Body.String(), "continuation") {
			t.Fatal("private continuation leaked")
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/prompts/"+id+"/resolve", strings.NewReader(`{"approve":true}`))
	req.Header.Set("Authorization", "Bearer "+mintJWTWith(t, "alice", nil))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("answer: %d %s", w.Code, w.Body)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(testPromptRaftTimeout):
		t.Fatal("answer did not resume chat")
	}
	if len(runner.resumed) != 1 {
		t.Fatal("approved chat did not resume exactly once")
	}
	rows, err := s.consoleOperations().PendingPrompts(t.Context(), &types.Claims{UserID: "alice"})
	if err != nil || len(rows.Prompts) != 0 {
		t.Fatalf("answered decision still listed: %v %v", rows, err)
	}
}

func TestWebChatDecisionWaitsPastConfiguredTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reg := NewPromptRegistry()
		runner := &approvalConsoleRunner{resumed: make(chan turn.Request, 1)}
		s := NewServer(RESTConfig{Prompts: reg, ConfirmationTTL: 5 * time.Minute, Bots: &memBots{recs: map[string]*pb.BotRecord{"worker": {Id: "worker", Owner: "user:alice", Enabled: true}}}}, runner)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		raised := make(chan string, 1)
		var failure string
		done := make(chan error, 1)
		go func() {
			done <- s.runBotChat(ctx, &types.Claims{UserID: "alice"}, "worker", "write", "", botChatJob{}, nil, func() (chatEmitter, error) {
				return func(event string, payload proto.Message) {
					if event == "needs_confirmation" {
						raised <- payload.(*pb.ConsoleConfirmation).PromptId
					}
					if event == "error" {
						failure = payload.(*pb.ConsoleFailure).Message
					}
				}, nil
			}, nil)
		}()
		id := <-raised
		time.Sleep(6 * time.Minute)
		synctest.Wait()
		p, err := reg.Get(id)
		if err != nil || p.Decision != PromptPending || p.ExpiresAt.Sub(p.CreatedAt) != KeepWaitingBackstop {
			t.Fatalf("owner decision expired: %+v %v", p, err)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		p, err = reg.Get(id)
		if err != nil || p.Decision != PromptTimedOut || failure != approvalCancelledReply {
			t.Fatalf("cancelled work not closed clearly: %+v %q %v", p, failure, err)
		}
	})
}

type decisionRoundTrip func(*http.Request) (*http.Response, error)

func (f decisionRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTelegramWebDecisionDeliveryFailureAndRecovery(t *testing.T) {
	reg := newRaftPrompts(t)
	p, err := reg.Create(NewPrompt{TurnID: "turn", Channel: botChannel, SessionID: "worker", RaisedFor: "alice", Reason: "Please approve this action", KeepWaiting: true})
	if err != nil {
		t.Fatal(err)
	}
	failed := true
	sends, edits := 0, 0
	var log bytes.Buffer
	client := &http.Client{Transport: decisionRoundTrip(func(r *http.Request) (*http.Response, error) {
		var body struct {
			Chat   int64 `json:"chat_id"`
			Markup struct {
				Buttons [][]map[string]string `json:"inline_keyboard"`
			} `json:"reply_markup"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.Chat != 42 {
			t.Fatal("wrong owner channel")
		}
		code, reply := http.StatusOK, `{"ok":true,"result":{"message_id":7}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			sends++
			if len(body.Markup.Buttons) != 1 || len(body.Markup.Buttons[0]) != 2 {
				t.Fatal("Approve and Deny missing")
			}
			if failed {
				code, reply = http.StatusForbidden, `{"ok":false,"description":"Forbidden: bot was blocked"}`
			}
		} else if strings.HasSuffix(r.URL.Path, "/editMessageText") {
			edits++
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(reply)), Header: make(http.Header)}, nil
	})}
	h, err := NewTelegramHandler(TelegramConfig{BotToken: "123:test", Mode: TelegramModePoll, HTTPClient: client, Prompts: reg, ChannelState: &noticeStateStore{}, NotificationRecipients: map[int64]string{42: "user:alice"}, Logger: slog.New(slog.NewTextHandler(&log, nil))}, &captureRunner{})
	if err != nil {
		t.Fatal(err)
	}
	empty := func(context.Context, string) ([]notify.Event, error) {
		t.Fatal("task notices must stay disabled")
		return nil, nil
	}
	if err := h.DispatchNotifications(t.Context(), empty); err == nil {
		t.Fatal("failed send was hidden")
	}
	current, err := reg.Get(p.ID)
	if err != nil || !current.DeliveryFailed || !strings.Contains(log.String(), "level=WARN") {
		t.Fatalf("delivery failure not visible: %+v %v %s", current, err, &log)
	}
	failed = false
	for range 2 {
		if err := h.DispatchNotifications(t.Context(), empty); err != nil {
			t.Fatal(err)
		}
	}
	current, err = reg.Get(p.ID)
	if err != nil || current.DeliveryFailed || sends != 2 {
		t.Fatalf("recovery lost receipt: sends=%d prompt=%+v err=%v", sends, current, err)
	}
	if err := reg.Resolve(p.ID, PromptDenied, PromptScopeOnce); err != nil {
		t.Fatal(err)
	}
	if err := h.DispatchNotifications(t.Context(), empty); err != nil {
		t.Fatal(err)
	}
	if edits != 1 {
		t.Fatal("answered decision kept its Telegram buttons")
	}
}

func TestTelegramOwnerDecisionChecksBindingAndAudience(t *testing.T) {
	for _, approve := range []bool{false, true} {
		t.Run(fmt.Sprint(approve), func(t *testing.T) {
			reg := NewPromptRegistry()
			p, err := reg.Create(NewPrompt{TurnID: "turn", Channel: botChannel, RaisedFor: "alice", KeepWaiting: true, Action: "tool:exposed_turn", Resource: "commitment_create"})
			if err != nil {
				t.Fatal(err)
			}
			var answers []string
			client := &http.Client{Transport: decisionRoundTrip(func(r *http.Request) (*http.Response, error) {
				if strings.HasSuffix(r.URL.Path, "/sendMessage") {
					var body struct{ Text string }
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Fatal(err)
					}
					answers = append(answers, body.Text)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true}`)), Header: make(http.Header)}, nil
			})}
			h, err := NewTelegramHandler(TelegramConfig{BotToken: "123:test", Mode: TelegramModePoll, Prompts: reg, HTTPClient: client, NotificationRecipients: map[int64]string{42: "user:alice"}, UserIDScopes: map[int64]string{42: "owner", 84: "owner"}, Identity: identity.NewResolver(nil).WithBindings(stubBindings{"telegram:42": "alice", "telegram:84": "bob"})}, &captureRunner{})
			if err != nil {
				t.Fatal(err)
			}
			verb := "deny"
			if approve {
				verb = "approve"
			}
			for _, user := range []int64{84, 42} {
				q := &tgCallbackQuery{Data: "decision:" + verb + ":" + p.ID, From: &tgUser{ID: user}, Message: &tgMessage{Chat: tgChat{ID: user, Type: "private"}}}
				h.handleCallbackQuery(t.Context(), q)
				got, err := reg.Get(p.ID)
				want := PromptPending
				if user == 42 {
					want = PromptDenied
					if approve {
						want = PromptApproved
					}
				}
				if err != nil || got.Decision != want || got.Scope != PromptScopeOnce {
					t.Fatalf("decision user=%d: %+v %v", user, got, err)
				}
			}
			want := "Denied: set a reminder."
			if approve {
				want = "Approved: set a reminder."
			}
			if len(answers) != 1 || answers[0] != want {
				t.Fatalf("callback answers: %q, want only %q", answers, want)
			}
		})
	}
}

func TestRemoteConsoleListsPendingDecisions(t *testing.T) {
	t.Parallel()
	reg := newRaftPrompts(t)
	p, err := reg.Create(NewPrompt{TurnID: "remote", Channel: botChannel, SessionID: "worker", RaisedFor: "alice", KeepWaiting: true})
	if err != nil {
		t.Fatal(err)
	}
	backend := NewServer(RESTConfig{Prompts: reg}, nil)
	front := NewServer(RESTConfig{RemoteConsole: testConsoleClient(t, backend), JWTValidator: webAuthValidator(t)}, nil)
	req := httptest.NewRequest(http.MethodGet, "/v1/prompts/", nil)
	req.Header.Set("Authorization", "Bearer "+mintJWTWith(t, "alice", nil))
	w := httptest.NewRecorder()
	front.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), p.ID) {
		t.Fatalf("forwarded pending decisions lost: %d %s", w.Code, w.Body)
	}
}

func TestPromptDeliveryFailureSurvivesPartialSuccess(t *testing.T) {
	reg := NewPromptRegistry()
	p, err := reg.Create(NewPrompt{TurnID: "turn", Channel: botChannel, RaisedFor: "alice", KeepWaiting: true})
	if err != nil {
		t.Fatal(err)
	}
	fail := true
	client := &http.Client{Transport: decisionRoundTrip(func(r *http.Request) (*http.Response, error) {
		var body struct {
			Chat int64 `json:"chat_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		code, reply := http.StatusOK, `{"ok":true,"result":{"message_id":9}}`
		if body.Chat == 1 && fail {
			code, reply = http.StatusForbidden, `{"ok":false,"description":"blocked"}`
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(reply)), Header: make(http.Header)}, nil
	})}
	h, err := NewTelegramHandler(TelegramConfig{BotToken: "123:test", Mode: TelegramModePoll, Prompts: reg, ChannelState: &noticeStateStore{}, HTTPClient: client, NotificationRecipients: map[int64]string{1: "user:alice", 2: "user:alice"}}, &captureRunner{})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.dispatchPromptDecisions(t.Context(), 1, "user:alice"); err == nil {
		t.Fatal("failed binding was hidden")
	}
	if err := h.dispatchPromptDecisions(t.Context(), 2, "user:alice"); err != nil {
		t.Fatal(err)
	}
	got, err := reg.Get(p.ID)
	if err != nil || !got.DeliveryFailed {
		t.Fatalf("working binding hid failed one: %+v %v", got, err)
	}
	fail = false
	if err := h.dispatchPromptDecisions(t.Context(), 1, "user:alice"); err != nil {
		t.Fatal(err)
	}
	got, err = reg.Get(p.ID)
	if err != nil || got.DeliveryFailed {
		t.Fatalf("recovered binding still failed: %+v %v", got, err)
	}
}

func TestTaskApprovalDeliveryFailureVisibleInConsole(t *testing.T) {
	tasks, state := taskPushStore(t)
	created, err := tasks.CreateTaskApproval(t.Context(), &pb.CreateTaskApprovalRequest{Owner: "user:alice", Actor: "user:alice"})
	if err != nil {
		t.Fatal(err)
	}
	pausePushTask(t, tasks, created.Record)
	reg := newRaftPrompts(t)
	blocked := true
	client := &http.Client{Transport: decisionRoundTrip(func(*http.Request) (*http.Response, error) {
		code, reply := http.StatusOK, `{"ok":true,"result":{"message_id":9}}`
		if blocked {
			code, reply = http.StatusForbidden, `{"ok":false,"description":"blocked"}`
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(reply)), Header: make(http.Header)}, nil
	})}
	h, err := NewTelegramHandler(TelegramConfig{BotToken: "123:test", Mode: TelegramModePoll, TaskApprovals: tasks, Prompts: reg, ChannelState: state, HTTPClient: client, NotificationRecipients: map[int64]string{42: "user:alice"}}, &captureRunner{})
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(RESTConfig{Prompts: reg}, nil)
	empty := func(context.Context, string) ([]notify.Event, error) {
		t.Fatal("ordinary notifications are disabled")
		return nil, nil
	}
	if err := h.DispatchNotifications(t.Context(), empty); err == nil {
		t.Fatal("failed task send was hidden")
	}
	view, err := s.consoleOperations().PendingPrompts(t.Context(), &types.Claims{UserID: "alice"})
	if err != nil || !view.DeliveryFailed || len(view.Prompts) != 0 {
		t.Fatalf("task delivery failure not visible: %+v %v", view, err)
	}
	// One failure retries on the next tick; a second waits out a backoff rather than raising a prompt every tick.
	if err := h.DispatchNotifications(t.Context(), empty); err == nil {
		t.Fatal("second failed task send was hidden")
	}
	blocked = false
	if err := h.DispatchNotifications(t.Context(), empty); err != nil {
		t.Fatal(err)
	}
	if view, err = s.consoleOperations().PendingPrompts(t.Context(), &types.Claims{UserID: "alice"}); err != nil || !view.DeliveryFailed {
		t.Fatalf("retried inside backoff: %+v %v", view, err)
	}
	h.notificationMu.Lock()
	clear(h.notificationRetry)
	h.notificationMu.Unlock()
	if err := h.DispatchNotifications(t.Context(), empty); err != nil {
		t.Fatal(err)
	}
	view, err = s.consoleOperations().PendingPrompts(t.Context(), &types.Claims{UserID: "alice"})
	if err != nil || view.DeliveryFailed {
		t.Fatalf("delivered task still failed: %+v %v", view, err)
	}
}

func TestConsoleAnswerResumesOriginalTelegramTurn(t *testing.T) {
	t.Parallel()
	reg := NewPromptRegistry()
	runner := &approvalConsoleRunner{resumed: make(chan turn.Request, 1)}
	client := &http.Client{Transport: decisionRoundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":{"message_id":7}}`)), Header: make(http.Header)}, nil
	})}
	h, err := NewTelegramHandler(TelegramConfig{BotToken: "123:test", Mode: TelegramModePoll, Prompts: reg, HTTPClient: client, TypingInterval: -1, InterimTimeout: -1}, runner)
	if err != nil {
		t.Fatal(err)
	}
	p, err := reg.Create(NewPrompt{TurnID: "telegram-turn", Channel: "telegram", Action: "tool:exec", Resource: "write_file", ChannelID: "42", SessionID: "42", RaisedFor: "alice", Continuation: &Continuation{Request: turn.Request{Claims: &types.Claims{UserID: "alice"}, Channel: "telegram", ChannelID: "42", Message: "write"}}})
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(RESTConfig{Prompts: reg, Telegram: h, JWTValidator: webAuthValidator(t)}, nil)
	req := httptest.NewRequest(http.MethodPost, "/v1/prompts/"+p.ID+"/resolve", strings.NewReader(`{"approve":true}`))
	req.Header.Set("Authorization", "Bearer "+mintJWTWith(t, "alice", nil))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("console could not answer Telegram: %d %s", w.Code, w.Body)
	}
	select {
	case <-runner.resumed:
	case <-time.After(time.Second):
		t.Fatal("console approval never resumed original channel")
	}
	s.chatTurns.wg.Wait()
}

func TestPromptDeliveryContinuesAfterStaleMessageEditFails(t *testing.T) {
	reg := NewPromptRegistry()
	first, err := reg.Create(NewPrompt{TurnID: "first", Channel: botChannel, RaisedFor: "alice", KeepWaiting: true})
	if err != nil {
		t.Fatal(err)
	}
	sends := 0
	client := &http.Client{Transport: decisionRoundTrip(func(r *http.Request) (*http.Response, error) {
		code, reply := http.StatusOK, `{"ok":true,"result":{"message_id":9}}`
		if strings.HasSuffix(r.URL.Path, "/editMessageText") {
			code, reply = http.StatusBadRequest, `{"ok":false,"description":"message to edit not found"}`
		} else {
			sends++
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(reply)), Header: make(http.Header)}, nil
	})}
	h, err := NewTelegramHandler(TelegramConfig{BotToken: "123:test", Mode: TelegramModePoll, Prompts: reg, ChannelState: &noticeStateStore{}, HTTPClient: client, NotificationRecipients: map[int64]string{42: "user:alice"}}, &captureRunner{})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.DispatchNotifications(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if err := reg.Resolve(first.ID, PromptDenied, PromptScopeOnce); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Create(NewPrompt{TurnID: "second", Channel: botChannel, RaisedFor: "alice", KeepWaiting: true}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := h.DispatchNotifications(t.Context(), nil); err == nil {
			t.Fatal("failed edit was hidden")
		}
	}
	if sends != 2 {
		t.Fatalf("stale edit blocked or resent the newer decision: %d sends", sends)
	}
}

func TestLongPromptNotificationLinksToFullConsoleDecision(t *testing.T) {
	reg := NewPromptRegistry()
	if _, err := reg.Create(NewPrompt{TurnID: "long", Channel: botChannel, RaisedFor: "alice", Reason: strings.Repeat("x", reviewInlineBytes+1), KeepWaiting: true}); err != nil {
		t.Fatal(err)
	}
	sends := 0
	client := &http.Client{Transport: decisionRoundTrip(func(r *http.Request) (*http.Response, error) {
		sends++
		var body struct {
			Text   string `json:"text"`
			Markup struct {
				Buttons [][]map[string]string `json:"inline_keyboard"`
			} `json:"reply_markup"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if len(body.Text) > reviewInlineBytes || len(body.Markup.Buttons) != 1 || len(body.Markup.Buttons[0]) != 1 || body.Markup.Buttons[0][0]["url"] != "https://console.example/approvals" {
			t.Fatalf("long decision was shortened beside an approval button: %+v", body)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":{"message_id":9}}`)), Header: make(http.Header)}, nil
	})}
	h, err := NewTelegramHandler(TelegramConfig{BotToken: "123:test", Mode: TelegramModePoll, Prompts: reg, ChannelState: &noticeStateStore{}, HTTPClient: client, ConsoleURL: "https://console.example", NotificationRecipients: map[int64]string{42: "user:alice"}}, &captureRunner{})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.DispatchNotifications(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if sends != 1 {
		t.Fatal("long decision was not delivered")
	}
}

func TestRestartRetiresOnlyItsOwnersWaitingPrompt(t *testing.T) {
	for _, owner := range []string{"alice", "bob"} {
		t.Run(owner, func(t *testing.T) {
			reg := newRaftPrompts(t)
			p, err := reg.Create(NewPrompt{TurnID: "work", Channel: botChannel, SessionID: "worker", RaisedFor: "alice", KeepWaiting: true})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "sessions.json")
			first := NewServer(RESTConfig{Prompts: reg}, nil)
			if err := first.chatTurns.open(t.Context(), path); err != nil {
				t.Fatal(err)
			}
			if _, _, err := first.chatTurns.create(owner, chatTurnRequest{ID: "waiting", Bot: "worker", Message: "write"}, func() {}); err != nil {
				t.Fatal(err)
			}
			data, err := protojson.Marshal(&pb.ConsoleConfirmation{PromptId: p.ID})
			if err != nil {
				t.Fatal(err)
			}
			if err := first.chatTurns.event(owner, "waiting", "needs_confirmation", data); err != nil {
				t.Fatal(err)
			}
			restarted := NewServer(RESTConfig{Prompts: reg}, nil)
			err = restarted.chatTurns.open(t.Context(), path)
			current, readErr := reg.Get(p.ID)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if owner == "bob" {
				if err != nil || current.Decision != PromptPending {
					t.Fatalf("restart cancelled another owner's prompt: %+v %v", current, err)
				}
				return
			}
			if err != nil || current.Decision == PromptPending {
				t.Fatalf("orphaned approval still waits after restart: %+v %v", current, err)
			}
			saved := restarted.chatTurns.get(owner, "waiting")
			if saved == nil || saved.State != "interrupted" || !strings.Contains(string(saved.Data), "send your request again") {
				t.Fatalf("restart gave no approval recovery guidance: %+v", saved)
			}
		})
	}
}
