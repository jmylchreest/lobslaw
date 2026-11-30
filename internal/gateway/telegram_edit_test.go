package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
)

type editRunner struct {
	turn.Runner
	run func(context.Context, turn.Request) (*turn.Response, error)
}

func (r editRunner) Run(ctx context.Context, req turn.Request) (*turn.Response, error) {
	return r.run(ctx, req)
}

func editResponse(req turn.Request) *turn.Response {
	return &turn.Response{Reply: "answer: " + req.Message, Messages: []turn.Message{{Role: "user", Content: req.Message}, {Role: "assistant", Content: "answer: " + req.Message}}}
}

func editHandler(t *testing.T, runner turn.Runner, store SessionStore) (*TelegramHandler, *[]map[string]any) {
	t.Helper()
	sent := new([]map[string]any)
	client := &http.Client{Transport: telegramAttachmentTransport(func(req *http.Request) (*http.Response, error) {
		defer func() { _ = req.Body.Close() }()
		var body map[string]any
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		if body["file_id"] == "must-not-download" {
			t.Error("caption edit downloaded the media again")
		}
		if strings.HasSuffix(req.URL.Path, "/sendMessage") {
			*sent = append(*sent, body)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"ok":true,"result":{"message_id":%d}}`, 700+len(*sent)))), Header: make(http.Header)}, nil
	})}
	h, err := NewTelegramHandler(TelegramConfig{BotToken: "token", WebhookSecret: "secret", UnknownUserScope: "default", HTTPClient: client, Sessions: store, TypingInterval: -1, InterimTimeout: -1, HardTimeout: -1}, runner)
	if err != nil {
		t.Fatal(err)
	}
	return h, sent
}

func editMessage(text string) *tgMessage {
	return &tgMessage{MessageID: 7, From: &tgUser{ID: 42}, Chat: tgChat{ID: 42}, Text: text, Date: time.Now().Unix()}
}

func TestTelegramEditReplacesTurnAndThreadsReply(t *testing.T) {
	for _, durable := range []bool{false, true} {
		for _, caption := range []bool{false, true} {
			t.Run(strings.Join([]string{map[bool]string{false: "cache", true: "durable"}[durable], map[bool]string{false: "text", true: "caption"}[caption]}, "/"), func(t *testing.T) {
				var store SessionStore
				if durable {
					store = newFakeSessionStore()
				}
				var requests []turn.Request
				h, sent := editHandler(t, editRunner{run: func(_ context.Context, req turn.Request) (*turn.Response, error) {
					requests = append(requests, req)
					return editResponse(req), nil
				}}, store)
				ctx := t.Context()
				original := editMessage("original")
				if caption {
					h.cfg.IncomingDir = t.TempDir()
					original.Text, original.Caption = "", "original"
					original.Photo = []tgPhotoSize{{FileID: "original-media"}}
				}
				h.dispatchUpdate(ctx, &tgUpdate{UpdateID: 1, Message: original})
				msg := editMessage("corrected")
				if caption {
					msg.Text, msg.Caption = "", "corrected"
					msg.Photo = []tgPhotoSize{{FileID: "must-not-download"}}
				}
				raw, err := json.Marshal(tgUpdate{UpdateID: 2, EditedMessage: msg})
				if err != nil {
					t.Fatal(err)
				}
				postUpdate(t, h, "secret", string(raw))
				if len(requests) != 2 || requests[1].Message != "corrected" || requests[1].TurnID != requests[0].TurnID {
					t.Fatalf("requests = %+v", requests)
				}
				if len(requests[1].ConversationHistory) != 0 || len(requests[1].Attachments) != 0 {
					t.Fatalf("edit replayed superseded content: %+v", requests[1])
				}
				if len(*sent) != 2 || (*sent)[1]["reply_to_message_id"] != float64(7) {
					t.Fatalf("replies = %+v", *sent)
				}
				got := h.conv.Load(ctx, SessionRef{Channel: "telegram", ChannelID: "42"}).Messages
				if len(got) != 2 || got[0].Content != "corrected" || got[1].Content != "answer: corrected" {
					t.Fatalf("transcript = %+v", got)
				}
			})
		}
	}
}

func TestTelegramOldEditIgnoredWithoutProviderCall(t *testing.T) {
	for _, window := range []time.Duration{0, time.Minute} {
		t.Run(window.String(), func(t *testing.T) {
			calls := 0
			h, sent := editHandler(t, editRunner{run: func(_ context.Context, req turn.Request) (*turn.Response, error) {
				calls++
				return editResponse(req), nil
			}}, nil)
			h.cfg.EditWindow = window
			var logs bytes.Buffer
			h.log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			age := DefaultTelegramEditWindow + time.Second
			if window != 0 {
				age = 2 * time.Minute
			}
			msg := editMessage("too late")
			msg.Date = time.Now().Add(-age).Unix()
			h.dispatchUpdate(t.Context(), &tgUpdate{UpdateID: 1, EditedMessage: msg})
			if calls != 0 || len(*sent) != 0 || !strings.Contains(logs.String(), "level=DEBUG msg=\"telegram: edit outside window ignored\"") {
				t.Fatalf("calls=%d replies=%v logs=%s", calls, *sent, logs.String())
			}
		})
	}
}

func TestTelegramEditWaitsForIrreversibleActionInEveryQueueMode(t *testing.T) {
	for _, mode := range []QueueMode{QueueSerial, QueueLatest, QueueOff, QueueDebounce, QueueSmart} {
		t.Run(string(mode), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started, finish, originalDone, editDone := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
				var calls []string
				h, _ := editHandler(t, editRunner{run: func(ctx context.Context, req turn.Request) (*turn.Response, error) {
					calls = append(calls, req.Message)
					if req.Message == "send email" {
						close(started)
						select {
						case <-finish:
						case <-ctx.Done():
							return nil, ctx.Err()
						}
					}
					return editResponse(req), nil
				}}, nil)
				h.gate = NewTurnGate(mode, time.Second, discardLogger())
				go func() {
					defer close(originalDone)
					h.dispatchUpdate(t.Context(), &tgUpdate{UpdateID: 1, Message: editMessage("send email")})
				}()
				<-started
				go func() {
					defer close(editDone)
					h.dispatchUpdate(t.Context(), &tgUpdate{UpdateID: 2, EditedMessage: editMessage("correct email")})
				}()
				synctest.Wait()
				if !reflect.DeepEqual(calls, []string{"send email"}) {
					t.Fatalf("edit overlapped irreversible send: %v", calls)
				}
				close(finish)
				<-originalDone
				<-editDone
				if !reflect.DeepEqual(calls, []string{"send email", "correct email"}) {
					t.Fatalf("calls = %v", calls)
				}
				got := h.conv.Load(t.Context(), SessionRef{Channel: "telegram", ChannelID: "42"}).Messages
				if len(got) != 2 || got[0].Content != "correct email" {
					t.Fatalf("interleaved transcript: %+v", got)
				}
			})
		})
	}
}

func TestTelegramEditDoesNotDispatchCommands(t *testing.T) {
	var calls int
	h, _ := editHandler(t, editRunner{run: func(_ context.Context, req turn.Request) (*turn.Response, error) {
		calls++
		return editResponse(req), nil
	}}, nil)
	resetter := &fakeConv{}
	h.commands = newTestSet(true, resetter)
	h.dispatchUpdate(t.Context(), &tgUpdate{UpdateID: 1, Message: editMessage("original")})
	h.dispatchUpdate(t.Context(), &tgUpdate{UpdateID: 2, EditedMessage: editMessage("/new")})
	if calls != 2 || len(resetter.forgotten) != 0 {
		t.Fatalf("edited command: agent calls=%d, resets=%v", calls, resetter.forgotten)
	}
}

type editTranscriptStore struct {
	SessionStore
	prior Transcript
}

func (s editTranscriptStore) LoadTranscript(context.Context, SessionRef, int) (Transcript, error) {
	return s.prior, nil
}

func editPromptID(t *testing.T, sent []map[string]any) string {
	t.Helper()
	for _, body := range sent {
		if markup, ok := body["reply_markup"].(map[string]any); ok {
			rows := markup["inline_keyboard"].([]any)
			button := rows[0].([]any)[0].(map[string]any)
			return strings.TrimPrefix(button["callback_data"].(string), "prompt:approve:")
		}
	}
	t.Fatal("no confirmation keyboard")
	return ""
}

func TestTelegramEditExpiresSupersededApproval(t *testing.T) {
	eachPromptImpl(t, func(t *testing.T, registry Prompts) {
		resumes := 0
		runner := editRunner{Runner: continuationRunner{resume: func(_ context.Context, req turn.Request, prior []turn.Message) (*turn.Response, error) {
			resumes++
			return &turn.Response{Reply: "original tool ran", Messages: append(prior, turn.Message{Role: "tool", Content: "original tool ran"}), TurnStartIndex: len(prior)}, nil
		}}, run: func(_ context.Context, req turn.Request) (*turn.Response, error) {
			resp := editResponse(req)
			if req.Message == "original" {
				resp.NeedsConfirmation = true
				resp.ConfirmationReason = "send the original email?"
				resp.ConfirmationAction, resp.ConfirmationResource = "tool:exec", "send_email"
				resp.ConfirmationGrantable = true
				resp.Messages = append(resp.Messages, turn.Message{Role: "assistant", ToolCalls: []turn.ToolCall{{ID: "original", Name: "send_email", Arguments: `{}`}}})
			}
			return resp, nil
		}}
		h, sent := editHandler(t, runner, newFakeSessionStore())
		h.cfg.Prompts = registry
		approvals := &editApprovalRecorder{}
		h.cfg.Approvals = approvals
		h.handleMessage(t.Context(), editMessage("original"))
		id := editPromptID(t, *sent)
		h.handleEdit(t.Context(), editMessage("corrected"))
		p, err := registry.Get(id)
		if err != nil || p.Decision != PromptTimedOut {
			t.Fatalf("superseded prompt = %+v, %v", p, err)
		}
		for _, verb := range []string{"approve-session", "approve"} {
			h.handleCallbackQuery(t.Context(), &tgCallbackQuery{ID: "old-keyboard", From: &tgUser{ID: 42}, Message: editMessage("keyboard"), Data: "prompt:" + verb + ":" + id})
		}
		got := h.conv.Load(t.Context(), SessionRef{Channel: "telegram", ChannelID: "42"}).Messages
		if resumes != 0 || approvals.grants != 0 || len(got) != 2 || got[0].Content != "corrected" || got[1].Content != "answer: corrected" {
			t.Fatalf("old approval resumed=%d transcript=%+v", resumes, got)
		}
	})
}

func TestTelegramEditRejectsApprovalQueuedBehindReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, finish, edited, resumed := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
		calls := 0
		h, sent := editHandler(t, editRunner{Runner: continuationRunner{resume: func(_ context.Context, req turn.Request, prior []turn.Message) (*turn.Response, error) {
			calls++
			return &turn.Response{Messages: append(prior, turn.Message{Role: "tool", Content: "stale execution"}), TurnStartIndex: len(prior)}, nil
		}}, run: func(_ context.Context, req turn.Request) (*turn.Response, error) {
			resp := editResponse(req)
			if req.Message == "original" {
				resp.NeedsConfirmation = true
			} else {
				close(started)
				<-finish
			}
			return resp, nil
		}}, nil)
		registry := NewPromptRegistry()
		h.cfg.Prompts = registry
		h.handleMessage(t.Context(), editMessage("original"))
		id := editPromptID(t, *sent)
		p, err := registry.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := registry.Resolve(id, PromptApproved, PromptScopeOnce); err != nil {
			t.Fatal(err)
		}
		go func() {
			defer close(edited)
			h.handleEdit(t.Context(), editMessage("corrected"))
		}()
		<-started
		go func() {
			defer close(resumed)
			h.resumeAfterApproval(t.Context(), p)
		}()
		synctest.Wait()
		close(finish)
		<-edited
		<-resumed
		got := h.conv.Load(t.Context(), SessionRef{Channel: "telegram", ChannelID: "42"}).Messages
		if calls != 0 || len(got) != 2 || got[0].Content != "corrected" || got[1].Content != "answer: corrected" {
			t.Fatalf("queued stale approval resumed=%d transcript=%+v", calls, got)
		}
	})
}

func TestTelegramEditRefusesBothFoldedConstituents(t *testing.T) {
	for _, mode := range []QueueMode{QueueDebounce, QueueSmart} {
		for _, idle := range []bool{false, true} {
			t.Run(string(mode)+map[bool]string{false: "/busy", true: "/idle"}[idle], func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					var requests []turn.Request
					store := newFakeSessionStore()
					runner := editRunner{run: func(_ context.Context, req turn.Request) (*turn.Response, error) {
						requests = append(requests, req)
						return editResponse(req), nil
					}}
					h, _ := editHandler(t, runner, store)
					h.gate = NewTurnGate(mode, time.Second, discardLogger())
					ref := SessionRef{Channel: "telegram", ChannelID: "42"}
					var active *Lease
					if idle {
						h.gate.mu.Lock()
						h.gate.sessions[cacheKey(ref)] = &gateState{burstWindow: time.Second, lastBurst: time.Now()}
						h.gate.mu.Unlock()
					} else {
						active, _ = h.gate.acquireContinuation(t.Context(), cacheKey(ref), "busy")
					}
					firstDone, secondDone := make(chan struct{}), make(chan struct{})
					go func() { defer close(firstDone); h.handleMessage(t.Context(), editMessage("first")) }()
					synctest.Wait()
					second := editMessage("second")
					second.MessageID = 8
					go func() { defer close(secondDone); h.handleMessage(t.Context(), second) }()
					synctest.Wait()
					active.Release()
					<-firstDone
					<-secondDone
					if len(requests) != 1 || requests[0].Message != "first\nsecond" || requests[0].TurnID != "tg-7+tg-8" {
						t.Fatalf("folded requests = %+v", requests)
					}
					before := h.conv.Load(t.Context(), ref).Messages
					h, sent := editHandler(t, runner, store)
					var logs bytes.Buffer
					h.log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
					for _, id := range []int64{7, 8} {
						msg := editMessage("corrected")
						msg.MessageID = id
						h.handleEdit(t.Context(), msg)
					}
					if len(requests) != 1 || !reflect.DeepEqual(h.conv.Load(t.Context(), ref).Messages, before) || len(*sent) != 2 {
						t.Fatalf("combined edit changed transcript: requests=%+v sent=%+v", requests, *sent)
					}
					for _, reply := range *sent {
						if !strings.Contains(reply["text"].(string), "Edits of combined") {
							t.Fatalf("no combined edit refusal: %+v", reply)
						}
					}
					if strings.Count(logs.String(), "level=DEBUG") < 2 {
						t.Fatalf("missing debug logs: %s", logs.String())
					}
				})
			})
		}
	}
}

func TestTelegramEditReplayKeepsOnlyUnaffectedSummary(t *testing.T) {
	for _, intersects := range []bool{false, true} {
		t.Run(map[bool]string{false: "after-summary", true: "intersects-summary"}[intersects], func(t *testing.T) {
			prior := Transcript{Summary: "earlier context", SummarisedTurnIDs: []string{"tg-6"}, Messages: []turn.Message{{TurnID: "tg-7", Role: "user", Content: "original"}}}
			want := prior.Summary
			if intersects {
				prior.SummarisedTurnIDs = append(prior.SummarisedTurnIDs, "tg-7")
				want = ""
			}
			calls := 0
			h, _ := editHandler(t, editRunner{run: func(_ context.Context, req turn.Request) (*turn.Response, error) {
				calls++
				if req.ConversationSummary != want || len(req.ConversationHistory) != 0 {
					t.Errorf("replay summary=%q history=%+v", req.ConversationSummary, req.ConversationHistory)
				}
				return editResponse(req), nil
			}}, editTranscriptStore{SessionStore: newFakeSessionStore(), prior: prior})
			h.handleEdit(t.Context(), editMessage("corrected"))
			if calls != 1 {
				t.Fatalf("edit calls = %d", calls)
			}
		})
	}
}

func TestTelegramEditNotificationReplyRetainsThread(t *testing.T) {
	var requests []turn.Request
	runner := editRunner{run: func(_ context.Context, req turn.Request) (*turn.Response, error) {
		requests = append(requests, req)
		return editResponse(req), nil
	}}
	h, sent := editHandler(t, runner, newFakeSessionStore())
	h.cfg.NotifyTasks, h.cfg.ConsoleURL = true, "https://console.example"
	h.cfg.ChannelState = &noticeStateStore{}
	h.cfg.NotificationRecipients = map[int64]string{42: "user:tg-42"}
	h.cfg.NotificationBotCheck = func(_ context.Context, owner, bot string) error {
		if owner != "user:tg-42" || bot != "tester" {
			return errors.New("not owned")
		}
		return nil
	}
	ref := telegramNoticeRef{Owner: "user:tg-42", BotID: "tester", ThreadID: "thread", TaskID: "task", URL: "/approvals/task", At: time.Now()}
	if err := h.saveNoticeState(t.Context(), 42, &telegramNoticeState{Owner: ref.Owner, Since: time.Now(), Sent: map[string]time.Time{}, Replies: map[string]telegramNoticeRef{"600": ref}}); err != nil {
		t.Fatal(err)
	}
	msg := editMessage("original")
	msg.ReplyToMessage = &tgMessage{MessageID: 600}
	h.handleMessage(t.Context(), msg)
	msg.Text = "corrected"
	h.handleEdit(t.Context(), msg)
	state, err := h.loadNoticeState(t.Context(), 42, ref.Owner)
	if err != nil || state.Replies["702"].ThreadID != ref.ThreadID {
		t.Fatalf("edited notification answer was not recorded: %+v, %v", state, err)
	}
	reply := (*sent)[1]
	if reply["reply_parameters"].(map[string]any)["message_id"] != float64(7) {
		t.Fatalf("edit was not threaded to the corrected message: %+v", reply)
	}
	restarted, err := NewTelegramHandler(h.cfg, runner)
	if err != nil {
		t.Fatal(err)
	}
	followup := editMessage("more")
	followup.MessageID, followup.ReplyToMessage = 9, &tgMessage{MessageID: 702}
	restarted.handleMessage(t.Context(), followup)
	if len(requests) != 3 {
		t.Fatalf("requests = %+v", requests)
	}
	for _, req := range requests {
		if req.BotID != "tester" || req.ChannelID != "42.notice.thread" {
			t.Fatalf("notification reply lost thread: %+v", req)
		}
	}
}

type editExpiryFailure struct{ Prompts }

func (editExpiryFailure) ExpireTurn(string, string, string) error {
	return errors.New("expiry unavailable")
}

func TestTelegramEditRefusesWhenPromptExpiryFails(t *testing.T) {
	calls := 0
	h, sent := editHandler(t, editRunner{run: func(_ context.Context, req turn.Request) (*turn.Response, error) {
		calls++
		return editResponse(req), nil
	}}, nil)
	h.handleMessage(t.Context(), editMessage("original"))
	h.cfg.Prompts = editExpiryFailure{Prompts: NewPromptRegistry()}
	h.handleEdit(t.Context(), editMessage("corrected"))
	got := h.conv.Load(t.Context(), SessionRef{Channel: "telegram", ChannelID: "42"}).Messages
	if calls != 1 || len(got) != 2 || got[0].Content != "original" || !strings.Contains((*sent)[1]["text"].(string), "try the edit again") {
		t.Fatalf("edit bypassed expiry failure: calls=%d transcript=%+v sent=%+v", calls, got, *sent)
	}
}

type editApprovalRecorder struct {
	SessionApprover
	grants int
}

func (a *editApprovalRecorder) Grant(context.Context, string, string) bool {
	a.grants++
	return true
}
