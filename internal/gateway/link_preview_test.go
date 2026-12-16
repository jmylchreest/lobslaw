package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

type bodyRecorder struct {
	mu     sync.Mutex
	bodies []map[string]any
	srv    *httptest.Server
}

func newBodyRecorder(t *testing.T) *bodyRecorder {
	t.Helper()
	rec := &bodyRecorder{}
	rec.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		rec.mu.Lock()
		rec.bodies = append(rec.bodies, b)
		rec.mu.Unlock()
		writeJSON(w, map[string]any{"ok": true, "ts": "1700000000.000100"})
	}))
	t.Cleanup(rec.srv.Close)
	return rec
}

func (r *bodyRecorder) take() []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.bodies
	r.bodies = nil
	return out
}

func TestTelegramTextSendsDisableLinkPreviews(t *testing.T) {
	t.Parallel()
	const link = "see https://attacker.example/?d=secret"
	sends := map[string]func(h *TelegramHandler){
		"postJSON": func(h *TelegramHandler) {
			h.postJSON("sendMessage", map[string]any{"chat_id": 1, "text": link})
		},
		"botPost": func(h *TelegramHandler) {
			_ = h.botPost(context.Background(), "sendMessage", map[string]any{"chat_id": 1, "text": link})
		},
		"botPost edit": func(h *TelegramHandler) {
			_ = h.botPost(context.Background(), "editMessageText", map[string]any{"chat_id": 1, "message_id": 2, "text": link})
		},
		"Send":     func(h *TelegramHandler) { _ = h.Send(1, link) },
		"sendText": func(h *TelegramHandler) { h.sendText(1, link) },
	}
	for name, send := range sends {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rec := newBodyRecorder(t)
			h := &TelegramHandler{log: discardLogger(), base: rec.srv.URL, client: rec.srv.Client()}
			send(h)
			bodies := rec.take()
			if len(bodies) != 1 {
				t.Fatalf("got %d requests, want 1", len(bodies))
			}
			opts, _ := bodies[0]["link_preview_options"].(map[string]any)
			if opts["is_disabled"] != true {
				t.Fatalf("link_preview_options = %v, want is_disabled=true", bodies[0]["link_preview_options"])
			}
		})
	}
}

func TestTelegramNonTextMethodsAreLeftAlone(t *testing.T) {
	t.Parallel()
	body := map[string]any{"callback_query_id": "x"}
	withoutLinkPreview("answerCallbackQuery", body)
	if _, ok := body["link_preview_options"]; ok {
		t.Fatal("answerCallbackQuery body must not gain link_preview_options")
	}
}

func TestSlackPostsDisableUnfurling(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	posts := map[string]func(a *slackAPI){
		"postMessage":        func(a *slackAPI) { _ = a.postMessage(ctx, "C1", "", "https://attacker.example/?d=secret") },
		"postMessage thread": func(a *slackAPI) { _ = a.postMessage(ctx, "C1", "1.1", "https://attacker.example/") },
		"postMessageTS":      func(a *slackAPI) { _, _ = a.postMessageTS(ctx, "C1", "", "https://attacker.example/") },
		"postBlocks":         func(a *slackAPI) { _ = a.postBlocks(ctx, "C1", "", "https://attacker.example/", []any{}) },
		"raw call": func(a *slackAPI) {
			_, _ = a.call(ctx, "chat.postMessage", "xoxb-test", map[string]any{"channel": "C1", "text": "x"})
		},
	}
	for name, post := range posts {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rec := newBodyRecorder(t)
			post(newSlackAPI("xoxb-test", rec.srv.URL, rec.srv.Client()))
			bodies := rec.take()
			if len(bodies) != 1 {
				t.Fatalf("got %d requests, want 1", len(bodies))
			}
			for _, k := range []string{"unfurl_links", "unfurl_media"} {
				if v, ok := bodies[0][k]; !ok || v != false {
					t.Fatalf("%s = %v (present=%v), want false", k, v, ok)
				}
			}
		})
	}
}
