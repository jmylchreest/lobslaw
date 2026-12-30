package gateway

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"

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

func TestTaskFollowupStaleAttentionDoesNotBlockRoutinePage(t *testing.T) {
	api, channelState := taskPushStore(t)
	task := followupTask(t, api)
	missing, _ := taskPushStore(t)
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.OpenStore(filepath.Join(t.TempDir(), "state.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	memorytest.ActivateTeams(t, store)
	for _, item := range []*pb.BotInboxItem{
		{Id: "attention", Recipient: "worker", RequestedBy: "user:alice", TaskId: task.Id, Status: pb.InboxStatus_INBOX_STATUS_WAITING, CreatedAt: timestamppb.Now()},
		{Id: "routine", Recipient: "worker", RequestedBy: "user:alice", Status: pb.InboxStatus_INBOX_STATUS_FAILED, Error: "Routine failed", CompletedAt: timestamppb.Now()},
	} {
		raw, err := proto.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Put(memory.BucketBotInbox, "worker:"+item.Id, raw); err != nil {
			t.Fatal(err)
		}
	}
	bot, err := proto.Marshal(&pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(memory.BucketBots, "worker", bot); err != nil {
		t.Fatal(err)
	}
	tg := followupTelegram(t, missing, channelState, nil)
	s := NewServer(RESTConfig{Users: []config.UserConfig{{ID: "alice"}}, TaskApprovals: api, Telegram: tg, Bots: memory.NewBotService(nil, store), Inbox: memory.NewInboxService(nil, store, 0)}, nil)
	page, err := s.telegramNotificationPage(t.Context(), "user:alice", "")
	if err != nil || len(page.Events) != 2 {
		t.Fatalf("stale attention blocked routine page: %+v %v", page, err)
	}
	tg.cfg.TaskApprovals = api
	page, err = s.telegramNotificationPage(t.Context(), "user:alice", "")
	if err != nil || len(page.Events) != 1 || page.Events[0].Body != "Routine failed" {
		t.Fatalf("waiting attention was not replaced: %+v %v", page, err)
	}
	t.Run("lookup-failure", func(t *testing.T) {
		failed, _, failedStore := taskPushStores(t)
		if err := failedStore.Close(); err != nil {
			t.Fatal(err)
		}
		tg.cfg.TaskApprovals = failed
		delivery := &taskPushDelivery{}
		tg.client.Transport = delivery.transport(t)
		tg.cfg.NotifyTasks = true
		tg.cfg.NotificationBotCheck = s.validateNotificationBot
		if err := tg.dispatchChatPages(t.Context(), 1, "user:alice", s.telegramNotificationPage); err != nil {
			t.Fatal(err)
		}
		if len(delivery.sent) != 1 || strings.Contains(delivery.sent[0].Text, "needs you") {
			t.Fatalf("sent unverified attention: %+v", delivery.sent)
		}
		receipts, err := tg.loadNoticeState(t.Context(), 1, "user:alice")
		if err != nil || len(receipts.Sent) != 1 {
			t.Fatalf("held attention marked sent: %+v %v", receipts, err)
		}
		tg.cfg.TaskApprovals = missing
		if err := tg.dispatchChatPages(t.Context(), 1, "user:alice", s.telegramNotificationPage); err != nil {
			t.Fatal(err)
		}
		if len(delivery.sent) != 2 {
			t.Fatalf("held attention not retried: %+v", delivery.sent)
		}
	})

	t.Run("decided", func(t *testing.T) { assertDecidedAttentionSuppressed(t, s, tg, api, store) })

}

// Run a real decision between the source's read and Telegram's delivery recheck.
type afterTaskRead struct {
	TaskApprovalAPI
	after func()
}

func (a *afterTaskRead) GetTaskApproval(ctx context.Context, q *pb.GetTaskApprovalRequest) (*pb.GetTaskApprovalResponse, error) {
	out, err := a.TaskApprovalAPI.GetTaskApproval(ctx, q)
	if err == nil && a.after != nil {
		after := a.after
		a.after = nil
		after()
	}
	return out, err
}

func assertDecidedAttentionSuppressed(t *testing.T, s *Server, tg *TelegramHandler, api *memory.TaskApprovalStore, store *memory.Store) {
	t.Helper()
	tg.cfg.TaskApprovals = api
	for _, resume := range []bool{false, true} {
		task := followupTask(t, api)
		raw, err := proto.Marshal(&pb.BotInboxItem{Id: "attention", Recipient: "worker", RequestedBy: task.Owner, TaskId: task.Id, Status: pb.InboxStatus_INBOX_STATUS_WAITING, CreatedAt: timestamppb.Now()})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Put(memory.BucketBotInbox, "worker:attention", raw); err != nil {
			t.Fatal(err)
		}
		raced := false
		s.cfg.TaskApprovals = &afterTaskRead{TaskApprovalAPI: api, after: func() {
			raced = true
			decided, err := api.DecideTaskApproval(t.Context(), &pb.DecideTaskApprovalRequest{Id: task.Id, Owner: task.Owner, Revision: task.Revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_ONCE})
			if err != nil {
				t.Fatal(err)
			}
			if resume {
				if _, err := api.ClaimTaskApproval(t.Context(), &pb.ClaimTaskApprovalRequest{Id: task.Id, Owner: task.Owner, Actor: task.Actor, Revision: decided.Record.Revision}); err != nil {
					t.Fatal(err)
				}
			}
		}}
		page, err := s.telegramNotificationPage(t.Context(), "user:alice", "")
		if !raced || err != nil || len(page.Events) != 1 || page.Events[0].Body != "Routine failed" {
			t.Fatalf("decided task sent attention: raced=%t %+v %v", raced, page, err)
		}
		got, err := api.GetTaskApproval(t.Context(), &pb.GetTaskApprovalRequest{Id: task.Id, Owner: task.Owner})
		want := pb.TaskApprovalState_TASK_APPROVAL_STATE_READY
		if resume {
			want = pb.TaskApprovalState_TASK_APPROVAL_STATE_RESUMING
		}
		if err != nil || got.GetRecord().GetState() != want {
			t.Fatalf("raced task state: %v %v", got, err)
		}
	}
}
