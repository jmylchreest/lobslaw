package gateway

import (
	"bytes"
	"context"
	"encoding/json"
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
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true}`)), Header: make(http.Header)}, nil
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
	h.dispatchUpdate(t.Context(), &tgUpdate{UpdateID: 1, EditedMessage: editMessage("/new")})
	if calls != 1 || len(resetter.forgotten) != 0 {
		t.Fatalf("edited command: agent calls=%d, resets=%v", calls, resetter.forgotten)
	}
}
