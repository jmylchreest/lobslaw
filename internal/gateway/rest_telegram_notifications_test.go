package gateway

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/notify"
	"github.com/jmylchreest/lobslaw/pkg/config"
)

// A complete empty page in quiet hours would retire every sent receipt, so it must be Incomplete.
func TestTelegramNotificationPageHonoursQuietHours(t *testing.T) {
	h, err := hearth.Open(t.TempDir(), hearth.Options{})
	if err != nil {
		t.Fatal(err)
	}
	const owner = "user:alice"
	down := errors.New("notification source unavailable")
	s := NewServer(RESTConfig{Hearth: h, Users: []config.UserConfig{{ID: "alice"}}, Bots: failingNotificationBots{err: down}}, nil)
	// The registry's error coming back proves the source was consulted.
	page, err := s.telegramNotificationPage(t.Context(), owner, "")
	if !errors.Is(err, down) || page.Incomplete {
		t.Fatalf("page did not come from the notification source unchanged: %+v, %v", page, err)
	}
	now := time.Now().UTC()
	body := `{"timezone":"UTC","quietStart":"` + now.Add(-time.Hour).Format("15:04") + `","quietEnd":"` + now.Add(time.Hour).Format("15:04") + `"}`
	w := httptest.NewRecorder()
	h.Serve(w, httptest.NewRequest(http.MethodPost, "/v1/hearth/settings", strings.NewReader(body)), owner)
	if w.Code != http.StatusOK {
		t.Fatalf("could not set quiet hours: %s", w.Body)
	}
	// No error now proves the source was not consulted.
	page, err = s.telegramNotificationPage(t.Context(), owner, "")
	if err != nil || !page.Incomplete || len(page.Events) != 0 || page.Next != "" {
		t.Fatalf("quiet hours must yield an incomplete empty page: %+v, %v", page, err)
	}
}

// Quiet hours starting mid-page-read hold the notice until quiet hours end.
func TestTelegramNoticeHeldWhenQuietStartsMidWalk(t *testing.T) {
	sends := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sends++
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":77}}`))
	}))
	defer api.Close()
	held := false
	reads := 0
	h, err := NewTelegramHandler(TelegramConfig{BotToken: "123:test", Mode: TelegramModePoll, APIBase: api.URL, HTTPClient: api.Client(), NotifyTasks: true, ConsoleURL: "http://127.0.0.1:8443", ChannelState: &noticeStateStore{}, NotificationRecipients: map[int64]string{42: "user:alice"}, NotificationBotCheck: func(context.Context, string, string) error { return nil }, NotificationHold: func(string, time.Time) bool { return held }}, &captureRunner{})
	if err != nil {
		t.Fatal(err)
	}
	// An over-retention receipt for the unread page: retiring it mid-walk would resend task-0.
	stale := time.Now().Add(-31 * 24 * time.Hour)
	state, err := h.loadNoticeState(t.Context(), 42, "user:alice")
	if err != nil {
		t.Fatal(err)
	}
	state.Sent[noticeHash("task-0")] = stale
	if err := h.saveNoticeState(t.Context(), 42, state); err != nil {
		t.Fatal(err)
	}
	source := func(_ context.Context, _ string, cursor string) (notify.EventPage, error) {
		reads++
		if cursor == "" {
			if reads == 1 {
				held = true // Quiet hours began while the page read was in flight.
			}
			return notify.EventPage{Events: []notify.Event{{ID: "task-1", BotID: "tester", URL: "/bots/tester", At: time.Now(), Attention: true}}, Next: "p2"}, nil
		}
		return notify.EventPage{Events: []notify.Event{{ID: "task-0", BotID: "tester", URL: "/bots/tester", At: time.Now(), Attention: true}}}, nil
	}
	if err := h.DispatchNotificationPages(t.Context(), source); err != nil {
		t.Fatal(err)
	}
	if sends != 0 {
		t.Fatalf("notice sent during quiet hours: %d sends", sends)
	}
	state, err = h.loadNoticeState(t.Context(), 42, "user:alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Sent) != 1 || !state.Sent[noticeHash("task-0")].Equal(stale) || len(state.Replies) != 0 {
		t.Fatalf("held walk changed receipt state: sent=%v replies=%v", state.Sent, state.Replies)
	}
	held = false
	if err := h.DispatchNotificationPages(t.Context(), source); err != nil {
		t.Fatal(err)
	}
	if sends != 1 {
		t.Fatalf("notice still held after quiet hours ended: %d sends, want 1", sends)
	}
	state, err = h.loadNoticeState(t.Context(), 42, "user:alice")
	if err != nil {
		t.Fatal(err)
	}
	if state.Sent[noticeHash("task-1")].IsZero() || len(state.Replies) != 1 {
		t.Fatalf("notice delivered after quiet hours left no receipt: sent=%v replies=%v", len(state.Sent), len(state.Replies))
	}
	if !state.Sent[noticeHash("task-0")].Equal(stale) {
		t.Fatalf("stale receipt for unread page was dropped and task-0 resent: sent=%v", state.Sent)
	}
}
