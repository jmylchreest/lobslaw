package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/memory"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func followupTask(t *testing.T, api *memory.TaskApprovalStore) *pb.TaskApprovalRecord {
	t.Helper()
	created, err := api.CreateTaskApproval(t.Context(), &pb.CreateTaskApprovalRequest{Owner: "user:alice", Actor: "user:alice"})
	if err != nil {
		t.Fatal(err)
	}
	return pausePushTask(t, api, created.Record)
}

func followupTelegram(t *testing.T, api TaskApprovalAPI, store ChannelStateStore, transport taskPushTransport) *TelegramHandler {
	t.Helper()
	return &TelegramHandler{cfg: TelegramConfig{BotToken: "123:followup", TaskApprovals: api, Prompts: NewPromptRegistry(), ChannelState: store, NotificationRecipients: map[int64]string{1: "user:alice"}}, log: discardLogger(), base: "https://telegram.test", client: &http.Client{Transport: transport}}
}

func TestTaskFollowupWaitingFirstPage(t *testing.T) {
	api, store := taskPushStore(t)
	for range int(telegramTaskPageSize) * 2 {
		task := followupTask(t, api)
		if _, err := api.CancelTaskApproval(t.Context(), &pb.CancelTaskApprovalRequest{Id: task.Id, Owner: task.Owner, Revision: task.Revision}); err != nil {
			t.Fatal(err)
		}
	}
	older := followupTask(t, api)
	latest := followupTask(t, api)
	delivery := &taskPushDelivery{}
	h := followupTelegram(t, api, store, delivery.transport(t))
	footer, err := h.listTasks(t.Context(), 1, "alice", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(delivery.sent) != 2 || !strings.Contains(delivery.sent[0].Text, latest.Id) || !strings.Contains(delivery.sent[1].Text, older.Id) || strings.Contains(footer, "Next page") {
		t.Fatalf("waiting page: %q %+v", footer, delivery.sent)
	}
	for range int(telegramTaskPageSize) {
		followupTask(t, api)
	}
	delivery.sent = nil
	footer, err = h.listTasks(t.Context(), 1, "alice", "")
	if err != nil {
		t.Fatal(err)
	}
	_, cursor, _ := strings.Cut(footer, "Next page: /tasks ")
	if cursor == "" || len(delivery.sent) != int(telegramTaskPageSize) {
		t.Fatalf("page: %q", footer)
	}
	delivery.sent = nil
	footer, err = h.listTasks(t.Context(), 1, "alice", cursor)
	if err != nil || len(delivery.sent) != 2 || strings.Contains(footer, "Next page") {
		t.Fatalf("last page: %q %+v %v", footer, delivery.sent, err)
	}
}

func TestTaskFollowupNoLinkPreview(t *testing.T) {
	h := followupTelegram(t, nil, nil, func(r *http.Request) (*http.Response, error) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		preview, _ := body["link_preview_options"].(map[string]any)
		if preview["is_disabled"] != true {
			t.Error("task review enables link previews")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":{"message_id":1}}`))}, nil
	})
	if _, err := h.sendTaskButtons(t.Context(), 1, "https://example.test/?secret=private"); err != nil {
		t.Fatal(err)
	}
}

func TestTaskFollowupQuietHoldAndWithdrawal(t *testing.T) {
	api, store := taskPushStore(t)
	task := followupTask(t, api)
	delivery := &taskPushDelivery{}
	h := followupTelegram(t, api, store, delivery.transport(t))
	held := true
	h.cfg.NotificationHold = func(string, time.Time) bool { return held }
	dispatch := func() {
		t.Helper()
		if err := h.DispatchNotifications(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
	}
	dispatch()
	if len(delivery.sent) != 0 {
		t.Fatal("decision sent during quiet hours")
	}
	held = false
	dispatch()
	if len(delivery.sent) != 1 {
		t.Fatal("held decision was dropped")
	}
	held = true
	if _, err := api.CancelTaskApproval(t.Context(), &pb.CancelTaskApprovalRequest{Id: task.Id, Owner: task.Owner, Revision: task.Revision}); err != nil {
		t.Fatal(err)
	}
	dispatch()
	if delivery.edits != 1 {
		t.Fatal("quiet hours held withdrawal")
	}
}

type failTaskReceiptStore struct {
	ChannelStateStore
	fail bool
}

func (s *failTaskReceiptStore) Put(ctx context.Context, c, k string, value []byte) error {
	if s.fail {
		return errors.New("receipt store unavailable")
	}
	return s.ChannelStateStore.Put(ctx, c, k, value)
}

func TestTaskFollowupFailedPromptAndReceipt(t *testing.T) {
	api, store := taskPushStore(t)
	task := followupTask(t, api)
	delivery := &taskPushDelivery{down: true}
	receipts := &failTaskReceiptStore{ChannelStateStore: store}
	h := followupTelegram(t, api, receipts, delivery.transport(t))
	if err := h.DispatchNotifications(t.Context(), nil); err == nil {
		t.Fatal("send should fail")
	}
	registry := h.cfg.Prompts.(*PromptRegistry)
	for _, p := range registry.prompts {
		if p.Decision == PromptPending {
			t.Error("failed send left pending prompt")
		}
	}
	delivery.down = false
	receipts.fail = true
	if err := h.DispatchNotifications(t.Context(), nil); err == nil {
		t.Fatal("receipt should fail")
	}
	if err := h.DispatchNotifications(t.Context(), nil); err == nil {
		t.Fatal("receipt retry should fail")
	}
	if len(delivery.sent) != 1 {
		t.Fatalf("resent after failed receipt write: %d", len(delivery.sent))
	}
	receipts.fail = false
	if err := h.DispatchNotifications(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if len(delivery.sent) != 1 {
		t.Fatal("receipt retry resent successful send")
	}
	if _, err := api.CancelTaskApproval(t.Context(), &pb.CancelTaskApprovalRequest{Id: task.Id, Owner: task.Owner, Revision: task.Revision}); err != nil {
		t.Fatal(err)
	}
	if err := h.DispatchNotifications(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if delivery.edits != 1 {
		t.Fatal("lost receipt prevented withdrawal")
	}
}

func TestTaskFollowupPromptUsesTaskExpiry(t *testing.T) {
	api, store := taskPushStore(t)
	task := followupTask(t, api)
	delivery := &taskPushDelivery{}
	h := followupTelegram(t, api, store, delivery.transport(t))
	if err := h.DispatchNotifications(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	for _, p := range h.cfg.Prompts.(*PromptRegistry).prompts {
		if p.ExpiresAt.Before(task.ExpiresAt.AsTime()) || p.ExpiresAt.After(task.ExpiresAt.AsTime().Add(time.Second)) {
			t.Fatal("prompt does not use the task expiry")
		}
	}
}

func TestTaskFollowupDetailsRetry(t *testing.T) {
	api, store := taskPushStore(t)
	created, err := api.CreateTaskApproval(t.Context(), &pb.CreateTaskApprovalRequest{Owner: "user:alice", Actor: "user:alice"})
	if err != nil {
		t.Fatal(err)
	}
	task := created.Record
	_, err = api.PauseTaskApproval(t.Context(), &pb.PauseTaskApprovalRequest{Id: task.Id, Owner: task.Owner, Actor: task.Actor, Revision: task.Revision, ClaimToken: task.ClaimedBy, TurnId: "turn", Operation: &pb.TaskOperation{CallId: "call", ToolName: "shell_command", Action: "shell:run", Resource: "!unclassified", Summary: strings.Repeat("x", reviewInlineBytes)}, Continuation: &pb.Continuation{Messages: []*pb.SessionMessage{{Role: "tool", PreparedToolCall: &pb.PreparedToolCall{CallId: "call", ToolName: "shell_command", TurnId: "turn", Params: map[string]string{"command": "pwd"}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	documents, buttons := 0, 0
	h := followupTelegram(t, api, store, func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/sendDocument") {
			documents++
		} else {
			buttons++
		}
		code, body := 200, `{"ok":true,"result":{"message_id":7}}`
		if buttons == 1 && !strings.HasSuffix(r.URL.Path, "/sendDocument") {
			code, body = 503, `{"ok":false}`
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	if err := h.DispatchNotifications(t.Context(), nil); err == nil {
		t.Fatal("button send should fail")
	}
	if err := h.DispatchNotifications(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if documents != 1 || buttons != 2 {
		t.Fatalf("details duplicated: documents=%d buttons=%d", documents, buttons)
	}
}

type observedTaskAPI struct {
	TaskApprovalAPI
	h *TelegramHandler
	t *testing.T
}

func (a observedTaskAPI) ListTaskApproval(ctx context.Context, q *pb.ListTaskApprovalRequest) (*pb.ListTaskApprovalResponse, error) {
	if !q.WaitingOnly {
		a.t.Error("decision poll requested finished history")
	}
	if q.Limit != types.MaxTaskApprovalListLimit {
		a.t.Errorf("inefficient page limit: %d", q.Limit)
	}
	if !a.h.notificationMu.TryLock() {
		a.t.Error("approval scan holds notification mutex")
	} else {
		a.h.notificationMu.Unlock()
	}
	return a.TaskApprovalAPI.ListTaskApproval(ctx, q)
}

func TestTaskFollowupScanAndNetworkUnlock(t *testing.T) {
	api, store := taskPushStore(t)
	followupTask(t, api)
	delivery := &taskPushDelivery{}
	h := followupTelegram(t, api, store, nil)
	h.cfg.TaskApprovals = observedTaskAPI{TaskApprovalAPI: api, h: h, t: t}
	transport := delivery.transport(t)
	h.client.Transport = taskPushTransport(func(r *http.Request) (*http.Response, error) {
		if !h.notificationMu.TryLock() {
			t.Error("Telegram call holds notification mutex")
		} else {
			h.notificationMu.Unlock()
		}
		return transport.RoundTrip(r)
	})
	if err := h.DispatchNotifications(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
}

func TestTaskFollowupOwnerChange(t *testing.T) {
	api, store := taskPushStore(t)
	h := followupTelegram(t, api, store, (&taskPushDelivery{}).transport(t))
	if err := h.commitTaskNotices(t.Context(), 1, &telegramTaskNoticeState{Owner: "user:bob", Decisions: map[string]telegramTaskNotice{"old": {TaskID: "private-old", Revision: 1, MessageID: 2}}}); err != nil {
		t.Fatal(err)
	}
	followupTask(t, api)
	if err := h.DispatchNotifications(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	state, err := h.loadTaskNotices(t.Context(), 1, "user:alice")
	if err != nil || state.Owner != "user:alice" || len(state.Decisions) != 1 {
		t.Fatalf("owner change: %+v %v", state, err)
	}
	if _, ok := state.Decisions["old"]; ok {
		t.Fatal("previous owner's receipts retained")
	}
}
