package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/notify"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

type taskPushTransport func(*http.Request) (*http.Response, error)

func (f taskPushTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func taskPushStore(t *testing.T) (*memory.TaskApprovalStore, ChannelStateStore) {
	t.Helper()
	api, state, _ := taskPushStores(t)
	return api, state
}

func taskPushStores(t *testing.T) (*memory.TaskApprovalStore, ChannelStateStore, *memory.Store) {
	t.Helper()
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
	_, transport := raft.NewInmemTransport("task-push")
	node, err := memory.NewRaft(memory.RaftConfig{NodeID: "task-push", LocalAddr: "task-push", DataDir: t.TempDir(), Bootstrap: true, Transport: transport}, memory.NewFSM(store))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := node.Shutdown(); err != nil {
			t.Error(err)
		}
	})
	if err := node.WaitForLeader(t.Context(), testPromptRaftTimeout); err != nil {
		t.Fatal(err)
	}
	api, err := memory.NewTaskApprovalStore(node, store)
	if err != nil {
		t.Fatal(err)
	}
	return api, memory.NewChannelStateService(node, store), store
}

func pausePushTask(t *testing.T, api *memory.TaskApprovalStore, task *pb.TaskApprovalRecord) *pb.TaskApprovalRecord {
	t.Helper()
	out, err := api.PauseTaskApproval(t.Context(), &pb.PauseTaskApprovalRequest{Id: task.Id, Owner: task.Owner, Actor: task.Actor, Revision: task.Revision, ClaimToken: task.ClaimedBy, TurnId: "turn", Operation: &pb.TaskOperation{CallId: "call", ToolName: "shell_command", Action: "shell:run", Resource: "!unclassified", Summary: "Review the prepared invocation"}, Continuation: &pb.Continuation{Messages: []*pb.SessionMessage{{Role: "tool", PreparedToolCall: &pb.PreparedToolCall{CallId: "call", ToolName: "shell_command", TurnId: "turn", Params: map[string]string{"command": "pwd"}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	return out.Record
}

func endPushedTask(t *testing.T, api *memory.TaskApprovalStore, h *TelegramHandler, task *pb.TaskApprovalRecord, prompt, ending string, dispatch func() error) *pb.TaskApprovalRecord {
	t.Helper()
	switch ending {
	case "telegram-approve", "telegram-deny":
		verb := strings.TrimPrefix(ending, "telegram-")
		if err := h.decideTask(t.Context(), 1, "alice", verb, prompt); err != nil {
			t.Fatal(err)
		}
	case "decision-retry":
		cancelled, cancel := context.WithCancel(t.Context())
		cancel()
		if err := h.decideTask(cancelled, 1, "alice", "approve", prompt); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled decision: %v", err)
		}
		if err := h.decideTask(t.Context(), 1, "alice", "approve", prompt); err != nil {
			t.Fatalf("failed decision consumed the button: %v", err)
		}
	case "cancel", "unreachable", "deleted":
		if _, err := api.CancelTaskApproval(t.Context(), &pb.CancelTaskApprovalRequest{Id: task.Id, Owner: task.Owner, Revision: task.Revision}); err != nil {
			t.Fatal(err)
		}
	case "expire":
		// A real short-lived task exercises expiry on a read without a sweeper write.
		if _, err := api.CancelTaskApproval(t.Context(), &pb.CancelTaskApprovalRequest{Id: task.Id, Owner: task.Owner, Revision: task.Revision}); err != nil {
			t.Fatal(err)
		}
		created, err := api.CreateTaskApproval(t.Context(), &pb.CreateTaskApprovalRequest{Owner: "user:alice", Actor: "user:alice", ExpiresAt: timestamppb.New(time.Now().Add(time.Second))})
		if err != nil {
			t.Fatal(err)
		}
		task = pausePushTask(t, api, created.Record)
		if err := dispatch(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Until(task.ExpiresAt.AsTime()))
	case "console", "revision":
		decided, err := api.DecideTaskApproval(t.Context(), &pb.DecideTaskApprovalRequest{Id: task.Id, Owner: task.Owner, Revision: task.Revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_ONCE})
		if err != nil {
			t.Fatal(err)
		}
		if ending == "revision" {
			claimed, err := api.ClaimTaskApproval(t.Context(), &pb.ClaimTaskApprovalRequest{Id: task.Id, Owner: task.Owner, Actor: task.Actor, Revision: decided.Record.Revision})
			if err != nil {
				t.Fatal(err)
			}
			task = pausePushTask(t, api, claimed.Record)
		}
	}
	return task
}

type taskPushDelivery struct {
	sent                    []telegramTaskMessage
	edits, attempts         int
	down, editDown, deleted bool
}

func (d *taskPushDelivery) transport(t *testing.T) taskPushTransport {
	t.Helper()
	return taskPushTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		func(w http.ResponseWriter, r *http.Request) {
			var msg telegramTaskMessage
			if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
				t.Error(err)
			}
			if strings.HasSuffix(r.URL.Path, "/sendMessage") {
				d.attempts++
				if d.down {
					http.Error(w, "unreachable", http.StatusServiceUnavailable)
					return
				}
				d.sent = append(d.sent, msg)
			} else if strings.HasSuffix(r.URL.Path, "/editMessageText") {
				d.edits++
				if d.deleted {
					w.WriteHeader(http.StatusBadRequest)
					writeJSON(w, map[string]any{"ok": false, "description": "Bad Request: message to edit not found"})
					return
				}
				if d.editDown {
					http.Error(w, "unreachable", http.StatusServiceUnavailable)
					return
				}
				if len(msg.Markup.Buttons) != 0 {
					t.Error("closed decision kept its buttons")
				}
			}
			writeJSON(w, map[string]any{"ok": true, "result": map[string]any{"message_id": len(d.sent) + 1}})
		}(w, r)
		return w.Result(), nil
	})
}

func TestTelegramTaskPushLifecycle(t *testing.T) {
	api, channelState := taskPushStore(t)
	for _, ending := range []string{"telegram-approve", "telegram-deny", "console", "decision-retry", "deleted", "cancel", "expire", "revision", "unreachable", "unbound"} {
		t.Run(ending, func(t *testing.T) {
			created, err := api.CreateTaskApproval(t.Context(), &pb.CreateTaskApprovalRequest{Owner: "user:alice", Actor: "user:alice"})
			if err != nil {
				t.Fatal(err)
			}
			task := pausePushTask(t, api, created.Record)
			delivery := &taskPushDelivery{down: ending == "unreachable", deleted: ending == "deleted"}
			h := &TelegramHandler{cfg: TelegramConfig{Prompts: NewPromptRegistry(), Identity: identity.NewResolver(nil).WithBindings(stubBindings{"telegram:1": "alice", "telegram:2": "bob"})}, log: discardLogger(), base: "https://telegram.test", client: &http.Client{Transport: delivery.transport(t)}}
			h.cfg.TaskApprovals, h.cfg.ChannelState = api, channelState
			h.cfg.BotToken = "123:" + ending
			h.cfg.NotificationRecipients = map[int64]string{1: "user:alice", 2: "user:bob"}
			if ending == "unbound" {
				h.cfg.NotificationRecipients = nil
			}
			source := func(context.Context, string) ([]notify.Event, error) {
				t.Error("routine notifications must remain optional")
				return nil, nil
			}
			dispatch := func() error { return h.DispatchNotifications(t.Context(), source) }
			if err := dispatch(); (err != nil) != delivery.down {
				t.Fatalf("dispatch: %v", err)
			}
			if ending == "unbound" {
				if delivery.attempts != 0 {
					t.Fatal("sent without a binding")
				}
				return
			}
			if delivery.down {
				got, err := api.GetTaskApproval(t.Context(), &pb.GetTaskApprovalRequest{Id: task.Id, Owner: task.Owner})
				if err != nil || got.GetRecord().GetState() != pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING {
					t.Fatalf("send failure changed authority: %v %v", got, err)
				}
				delivery.down = false
				if err := dispatch(); err != nil {
					t.Fatal(err)
				}
				if delivery.attempts != 2 {
					t.Fatalf("no retry: %d attempts", delivery.attempts)
				}
			}
			if len(delivery.sent) != 1 || len(delivery.sent[0].Markup.Buttons) != 1 || len(delivery.sent[0].Markup.Buttons[0]) != 2 {
				t.Fatalf("missing single decision push: %+v", delivery.sent)
			}
			prompt := strings.TrimPrefix(delivery.sent[0].Markup.Buttons[0][0].Data, "task:approve:")
			// Loading receipts afresh must not send the same revision again.
			if err := dispatch(); err != nil {
				t.Fatal(err)
			}
			if len(delivery.sent) != 1 {
				t.Fatalf("resent revision: %+v", delivery.sent)
			}
			task = endPushedTask(t, api, h, task, prompt, ending, dispatch)
			if ending == "revision" {
				delivery.editDown = true
				if err := dispatch(); err == nil {
					t.Fatal("edit failure was hidden")
				}
				if len(delivery.sent) != 2 {
					t.Fatal("failed old-message edit blocked the new revision")
				}
				delivery.editDown = false
			}
			if err := dispatch(); err != nil {
				t.Fatal(err)
			}
			if delivery.edits == 0 {
				t.Fatal("closed or superseded decision was not withdrawn")
			}
			if ending == "revision" {
				if len(delivery.sent) != 2 {
					t.Fatalf("new revision not pushed: %+v", delivery.sent)
				}
				if err := h.decideTask(t.Context(), 1, "alice", "approve", prompt); !errors.Is(err, errTaskChanged) {
					t.Fatalf("old revision accepted: %v", err)
				}
				if _, err := api.CancelTaskApproval(t.Context(), &pb.CancelTaskApprovalRequest{Id: task.Id, Owner: task.Owner, Revision: task.Revision}); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestTelegramReviewRequestErrorIsFixed(t *testing.T) {
	h := &TelegramHandler{cfg: TelegramConfig{BotToken: "123:private-token"}, base: "%invalid"}
	if _, err := h.sendTaskButtons(t.Context(), 1, "Decide task"); err == nil || err.Error() != "invalid Telegram review request" {
		t.Fatalf("request error was not fixed: %v", err)
	}
}

func TestTelegramTaskPushLifetime(t *testing.T) {
	api, state := taskPushStore(t)
	task := followupTask(t, api)
	delivery := &taskPushDelivery{}
	h := followupTelegram(t, api, state, delivery.transport(t))
	h.cfg.ConfirmationTTL = time.Nanosecond
	if err := h.DispatchNotifications(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if len(delivery.sent) != 1 {
		t.Fatalf("pushes: %d", len(delivery.sent))
	}
	id := strings.TrimPrefix(delivery.sent[0].Markup.Buttons[0][0].Data, "task:approve:")
	prompt, err := h.cfg.Prompts.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if prompt.ExpiresAt.Before(task.ExpiresAt.AsTime().Add(-time.Second)) {
		t.Fatal("pushed prompt expires before its waiting task")
	}
	if err := h.decideTask(t.Context(), 1, "alice", "approve", id); err != nil {
		t.Fatalf("decision after conversation timeout: %v", err)
	}
	got, err := api.GetTaskApproval(t.Context(), &pb.GetTaskApprovalRequest{Id: task.Id, Owner: task.Owner})
	if err != nil || got.GetRecord().GetState() != pb.TaskApprovalState_TASK_APPROVAL_STATE_READY {
		t.Fatalf("decision: %v %v", got, err)
	}
}
