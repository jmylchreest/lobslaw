package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/identity"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type telegramTaskAPI struct {
	TaskApprovalAPI
	task      *pb.TaskApprovalRecord
	list      *pb.ListTaskApprovalRequest
	get       *pb.GetTaskApprovalRequest
	decisions []*pb.DecideTaskApprovalRequest
	decideErr error
}

func (f *telegramTaskAPI) ListTaskApproval(_ context.Context, q *pb.ListTaskApprovalRequest) (*pb.ListTaskApprovalResponse, error) {
	f.list = q
	return &pb.ListTaskApprovalResponse{Records: []*pb.TaskApprovalRecord{f.task}, NextAfterId: "next-task"}, nil
}

func (f *telegramTaskAPI) GetTaskApproval(_ context.Context, q *pb.GetTaskApprovalRequest) (*pb.GetTaskApprovalResponse, error) {
	f.get = q
	// Like the store, never show one owner another's task.
	if q.Owner != f.task.Owner {
		return nil, status.Error(codes.NotFound, "task not found")
	}
	return &pb.GetTaskApprovalResponse{Record: f.task}, nil
}

func (f *telegramTaskAPI) DecideTaskApproval(_ context.Context, q *pb.DecideTaskApprovalRequest) (*pb.DecideTaskApprovalResponse, error) {
	f.decisions = append(f.decisions, q)
	return &pb.DecideTaskApprovalResponse{}, f.decideErr
}

type telegramTaskMessage struct {
	Text   string `json:"text"`
	Markup struct {
		Buttons [][]struct {
			Text string `json:"text"`
			Data string `json:"callback_data"`
		} `json:"inline_keyboard"`
	} `json:"reply_markup"`
}

func taskTelegram(t *testing.T) (*TelegramHandler, *telegramTaskAPI, *[]telegramTaskMessage) {
	t.Helper()
	messages := []telegramTaskMessage{}
	srv := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			var msg telegramTaskMessage
			if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
				t.Error(err)
			}
			messages = append(messages, msg)
		}
		if strings.HasSuffix(r.URL.Path, "/sendDocument") {
			messages = append(messages, telegramTaskMessage{Text: "[document] " + r.FormValue("caption")})
		}
		writeJSON(w, map[string]any{"ok": true})
	}))
	t.Cleanup(srv.Close)
	fake := &telegramTaskAPI{task: &pb.TaskApprovalRecord{Id: "waiting-task", Owner: "user:alice", Actor: "bot:helper", Revision: 7, State: pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour)), Operation: &pb.TaskOperation{Action: "tool:exec", Resource: "shell_command", Summary: "Review the prepared invocation"}}}
	h := &TelegramHandler{cfg: TelegramConfig{TaskApprovals: fake, Prompts: NewPromptRegistry(), CommandAuthorizer: fakeAuthz{allow: true}, UserIDScopes: map[int64]string{1: "owner", 2: "owner"}, Identity: identity.NewResolver(nil).WithBindings(stubBindings{"telegram:1": "alice", "telegram:2": "bob"})}, log: discardLogger(), base: srv.URL, client: srv.Client()}
	return h, fake, &messages
}

func taskButton(t *testing.T, h *TelegramHandler, messages *[]telegramTaskMessage, verb string) *tgCallbackQuery {
	t.Helper()
	if _, err := h.listTasks(t.Context(), 1, "alice", ""); err != nil {
		t.Fatal(err)
	}
	for _, msg := range *messages {
		for _, row := range msg.Markup.Buttons {
			for _, button := range row {
				if strings.HasPrefix(button.Data, "task:"+verb+":") {
					return &tgCallbackQuery{ID: "tap", Data: button.Data, From: &tgUser{ID: 1, Username: "renamed"}, Message: &tgMessage{Chat: tgChat{ID: 1, Type: "private"}}}
				}
			}
		}
	}
	t.Fatalf("no %s task button: %+v", verb, *messages)
	return nil
}

func taskMessagesContain(messages []telegramTaskMessage, text string) bool {
	for _, msg := range messages {
		if strings.Contains(msg.Text, text) {
			return true
		}
	}
	return false
}

func TestTelegramTaskOwnerDecisions(t *testing.T) {
	for _, verb := range []string{"approve", "deny"} {
		t.Run(verb, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				h, fake, messages := taskTelegram(t)
				q := taskButton(t, h, messages, verb)
				h.handleCallbackQuery(t.Context(), q)
				if len(fake.decisions) != 1 {
					t.Fatalf("decisions = %v; messages = %+v", fake.decisions, *messages)
				}
				choice := pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_ONCE
				if verb == "deny" {
					choice = pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_DENY
				}
				want := &pb.DecideTaskApprovalRequest{Id: "waiting-task", Owner: "user:alice", Revision: 7, Choice: choice}
				if !proto.Equal(fake.decisions[0], want) {
					t.Fatalf("decision = %v, want %v", fake.decisions[0], want)
				}
				if fake.list.Owner != "user:alice" || fake.list.Limit <= 0 || fake.get.Owner != "user:alice" {
					t.Fatalf("unbounded or unowned reads: list=%v get=%v", fake.list, fake.get)
				}
				h.handleCallbackQuery(t.Context(), q)
				if len(fake.decisions) != 1 {
					t.Fatal("a second tap decided twice")
				}
			})
		})
	}
}

func TestTelegramTaskCallbackGuards(t *testing.T) {
	cases := []struct {
		name string
		want string
	}{
		{name: "non-owner", want: "not for you"},
		{name: "group-non-owner", want: "not for you"},
		{name: "current-owner", want: "not addressed to you"},
		{name: "stale-revision", want: "stale"},
		{name: "expired", want: "expired"},
		{name: "policy-revoked", want: "not authorised"},
		{name: "generic-always", want: "task buttons"},
		{name: "budget-forged-approve", want: "Budget extensions"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				h, fake, messages := taskTelegram(t)
				q := taskButton(t, h, messages, "approve")
				id := strings.TrimPrefix(q.Data, "task:approve:")
				switch tc.name {
				case "non-owner":
					q.From.ID = 2
				case "group-non-owner":
					q.From.ID = 2
					q.Message.Chat = tgChat{ID: -100, Type: "supergroup"}
				case "current-owner":
					fake.task.Owner = "user:bob"
				case "stale-revision":
					fake.task.Revision++
				case "expired":
					registry := h.cfg.Prompts.(*PromptRegistry)
					registry.mu.Lock()
					registry.prompts[id].ExpiresAt = time.Now().Add(-time.Second)
					registry.mu.Unlock()
				case "policy-revoked":
					h.cfg.CommandAuthorizer = fakeAuthz{allow: false}
				case "generic-always":
					q.Data = "prompt:approve-always:" + id
				case "budget-forged-approve":
					fake.task.Operation.RequiresBudgetExtension = true
				}
				*messages = nil
				h.handleCallbackQuery(t.Context(), q)
				if len(fake.decisions) != 0 || !taskMessagesContain(*messages, tc.want) {
					t.Fatalf("decisions=%v; want refusal %q, messages=%+v", fake.decisions, tc.want, *messages)
				}
			})
		})
	}
}

func TestTelegramTaskBudgetOffersOnlyDeny(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, fake, messages := taskTelegram(t)
		fake.task.Operation.RequiresBudgetExtension = true
		q := taskButton(t, h, messages, "deny")
		buttons := 0
		for _, msg := range *messages {
			for _, row := range msg.Markup.Buttons {
				for _, button := range row {
					buttons++
					if button.Text != "Deny" || !strings.HasPrefix(button.Data, "task:deny:") {
						t.Fatalf("unexpected budget button: %+v", button)
					}
				}
			}
		}
		if buttons != 1 || !taskMessagesContain(*messages, "console or the REST API") {
			t.Fatalf("missing budget guidance or denial: %+v", *messages)
		}
		h.handleCallbackQuery(t.Context(), q)
		if len(fake.decisions) != 1 || fake.decisions[0].Choice != pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_DENY {
			t.Fatalf("budget denial: %v", fake.decisions)
		}
	})
}

func TestTelegramTaskDecisionRaceIsStale(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, fake, messages := taskTelegram(t)
		q := taskButton(t, h, messages, "approve")
		fake.decideErr = status.Error(codes.Aborted, "task revision conflict")
		*messages = nil
		h.handleCallbackQuery(t.Context(), q)
		if len(fake.decisions) != 1 || fake.decisions[0].Revision != 7 || !taskMessagesContain(*messages, "stale") {
			t.Fatalf("race not reported: decisions=%v messages=%+v", fake.decisions, *messages)
		}
	})
}

func TestTelegramTaskPromptExpires(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, fake, messages := taskTelegram(t)
		fake.task.ExpiresAt = timestamppb.New(time.Now().Add(time.Second))
		q := taskButton(t, h, messages, "approve")
		p, err := h.cfg.Prompts.Get(strings.TrimPrefix(q.Data, "task:approve:"))
		if err != nil {
			t.Fatal(err)
		}
		if p.ExpiresAt.After(fake.task.ExpiresAt.AsTime()) {
			t.Fatal("prompt outlives the task")
		}
		synctest.Sleep(2 * time.Second)
		*messages = nil
		h.handleCallbackQuery(t.Context(), q)
		if len(fake.decisions) != 0 || !taskMessagesContain(*messages, "expired") {
			t.Fatalf("expired prompt decided: decisions=%v messages=%+v", fake.decisions, *messages)
		}
	})
}

func TestTelegramTaskCommandIsPrivateAndBounded(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, fake, _ := taskTelegram(t)
		h.commands = NewCommandSet(fakeAuthz{allow: true}, discardLogger())
		h.registerTaskCommand()
		req := CommandRequest{Name: "tasks", Claims: &types.Claims{UserID: "alice"}, Session: SessionRef{ChannelID: "1"}, Shared: true}
		if got := h.commands.Dispatch(t.Context(), req); !strings.Contains(got, "direct message") || fake.list != nil {
			t.Fatalf("group exposed tasks: %s", got)
		}
		req.Shared, req.Args = false, "previous-task"
		got := h.commands.Dispatch(t.Context(), req)
		if fake.list == nil || fake.list.Owner != "user:alice" || fake.list.AfterId != "previous-task" || fake.list.Limit != telegramTaskPageSize || !strings.Contains(got, "/tasks next-task") {
			t.Fatalf("pagination: list=%v reply=%q", fake.list, got)
		}
	})
}

func TestTelegramTaskLongDetailsArriveBeforeButtons(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, _, messages := taskTelegram(t)
		long := strings.Repeat("x", reviewInlineBytes)
		op := h.cfg.TaskApprovals.(*telegramTaskAPI).task.Operation
		op.Summary, op.HasHiddenParts = long, true
		taskButton(t, h, messages, "approve")
		if asked := (*messages)[1].Text; !strings.Contains(asked, hiddenTaskNote) {
			t.Fatalf("hidden parts went unmentioned beside the buttons: %q", asked)
		}
		if len(*messages) < 2 || (*messages)[0].Text != "[document] Complete task details." || taskMessagesContain(*messages, long) {
			t.Fatalf("long details were not sent as a document before the buttons: %d messages", len(*messages))
		}
	})
}
