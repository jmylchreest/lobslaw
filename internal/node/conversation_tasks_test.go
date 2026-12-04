package node

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestConversationCreatesTaskOnlyWhenModelChooses(t *testing.T) {
	provider := compute.NewMockProviderFunc(func(req compute.ChatRequest, index int) (compute.MockResponse, error) {
		switch index {
		case 0:
			return compute.MockResponse{Content: "Hello!"}, nil
		case 1:
			return compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "queue", Name: "task_create", Arguments: `{"subject":"Backup plan","body":"Prepare a backup plan for the staging server."}`}}}, nil
		case 2:
			return compute.MockResponse{Content: "I queued the backup plan."}, nil
		case 3:
			for _, tool := range req.Tools {
				if tool.Name == "task_create" {
					t.Error("queued task can recursively create itself")
				}
			}
			for _, message := range req.Messages {
				if strings.Contains(message.Content, "PRIVATE-CHAT") {
					t.Error("queued task inherited unrelated conversation history")
				}
			}
			return compute.MockResponse{Content: "Backup plan complete."}, nil
		default:
			return compute.MockResponse{}, errors.New("unexpected model call")
		}
	})
	calls, forbidden := 0, 0
	n, _ := bootTeamTaskNode(t, auditTaskConfig(t), provider, &calls, &forbidden)
	ctx := t.Context()
	if _, err := n.botSvc.Put(ctx, &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	request := turn.Request{BotID: "worker", Principal: identity.Bot("worker"), Claims: &types.Claims{UserID: "alice"}, Message: "Hello"}
	reply, err := n.agent.Run(ctx, request)
	if err != nil || reply.Reply != "Hello!" {
		t.Fatalf("greeting failed: %v, %v", reply, err)
	}
	items, err := n.inboxSvc.List(ctx, "worker", memory.InboxFilter{})
	if err != nil || len(items) != 0 {
		t.Fatalf("greeting created work: %v, %v", items, err)
	}
	request.Message = "Create a task to prepare a backup plan for staging."
	request.ConversationHistory = []turn.Message{{Role: "user", Content: "PRIVATE-CHAT"}}
	reply, err = n.agent.Run(ctx, request)
	if err != nil || len(reply.ToolCalls) != 1 || reply.ToolCalls[0].ExecutionStatus != turn.ReceiptExecuted {
		t.Fatalf("model did not queue work: %v, %v", reply, err)
	}
	items, err = n.inboxSvc.List(ctx, "worker", memory.InboxFilter{})
	if err != nil || len(items) != 1 || items[0].Status != pb.InboxStatus_INBOX_STATUS_PENDING || items[0].Kind != pb.InboxKind_INBOX_KIND_TASK {
		t.Fatalf("missing queued task: %v, %v", items, err)
	}
	if err := n.drainOneInboxItem(ctx, "worker"); err != nil {
		t.Fatal(err)
	}
	item, err := n.inboxSvc.Get(ctx, "worker", items[0].Id)
	if err != nil || item.Status != pb.InboxStatus_INBOX_STATUS_DONE || item.TaskId == "" || item.Result != "Backup plan complete." {
		t.Fatalf("queued task did not complete: %v, %v", item, err)
	}
}

func TestInterruptedTaskIsNotReportedCompleted(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	provider := compute.NewMockProviderFunc(func(compute.ChatRequest, int) (compute.MockResponse, error) {
		cancel()
		return compute.MockResponse{}, context.Canceled
	})
	calls, forbidden := 0, 0
	n, _ := bootTeamTaskNode(t, auditTaskConfig(t), provider, &calls, &forbidden)
	if _, err := n.botSvc.Put(t.Context(), &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	bot, err := botResolverOrNil(n.botSvc).ResolveBot(t.Context(), "worker")
	if err != nil {
		t.Fatal(err)
	}
	response, err := n.startTeamTask(ctx, compute.ProcessMessageRequest{Bot: bot, BotID: "worker", Claims: &types.Claims{UserID: "alice"}, Message: "Do assigned work"}, nil)
	if !errors.Is(err, context.Canceled) || response == nil || response.TaskID == "" {
		t.Fatalf("interruption was swallowed: %v, %v", response, err)
	}
	task, err := n.taskApprovalAPI().GetTaskApproval(t.Context(), &pb.GetTaskApprovalRequest{Id: response.TaskID, Owner: "user:alice"})
	if err != nil || task.Record.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_OUTCOME_UNKNOWN {
		t.Fatalf("interrupted task recorded as success: %v, %v", task, err)
	}
	if len(provider.Calls()) != 1 || len(task.Record.Transcript) == 0 {
		t.Fatal("task lost evidence or made an unnecessary summary call")
	}
}

func TestPrivateJobProposesSkillAfterCompletion(t *testing.T) {
	provider := compute.NewMockProviderFunc(func(req compute.ChatRequest, _ int) (compute.MockResponse, error) {
		if len(req.Messages) == 2 && strings.Contains(req.Messages[0].Content, "committed final result") {
			return compute.MockResponse{Content: `{"action":"new","name":"check-report-sources","description":"Check sources before finalizing a report","body":"Match each claim against its source and list anything not verified.","distinct":true}`}, nil
		}
		return compute.MockResponse{Content: "I matched the claims against their sources and listed the unverified ones."}, nil
	})
	cfg := auditTaskConfig(t)
	cfg.SelfLearningMode = "propose"
	calls, forbidden := 0, 0
	n, _ := bootTeamTaskNode(t, cfg, provider, &calls, &forbidden)
	// The fixture uses a manually installed agent on a memory/storage node.
	// Like the compute bootstrap, wire the fork once its role map exists.
	var err error
	n.roleMap, err = compute.NewRoleMap(provider, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := n.wireReviewFork(); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err := n.botSvc.Put(ctx, &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	request := turn.Request{BotID: "worker", Channel: "bot", ChannelID: "worker", Claims: &types.Claims{UserID: "alice"}, Message: "Check this report's claims against its sources.", SharedConversation: true}
	shared, err := n.startBotChatTask(ctx, request)
	if err != nil || shared.GetPrivateReviewOrigin() {
		t.Fatalf("shared job was marked private: %v, %v", shared, err)
	}
	request.SharedConversation = false
	task, err := n.startBotChatTask(ctx, request)
	if err != nil || task.GetState() != pb.TaskApprovalState_TASK_APPROVAL_STATE_COMPLETED || !task.GetPrivateReviewOrigin() {
		t.Fatalf("private job did not commit: %v, %v", task, err)
	}
	deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for {
		rows, err := n.selfTaught.List(memory.SelfTaughtQuery{Owner: "bot:worker"})
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 0 {
			if len(rows) != 1 || rows[0].TurnId != task.TurnId || rows[0].SessionId != task.SessionId || rows[0].State != pb.SelfTaughtState_SELF_TAUGHT_STATE_PROPOSED || rows[0].Origin != pb.SelfTaughtOrigin_SELF_TAUGHT_ORIGIN_REVIEW_FORK {
				t.Fatalf("expected one pending proposal from the private job: %v", rows)
			}
			break
		}
		select {
		case <-deadline.Done():
			t.Fatal("private job did not produce a proposal")
		case <-poll.C:
		}
	}
}

func TestPrivateBotChatTaskPersistsOriginAndInboxLink(t *testing.T) {
	provider := compute.NewMockProvider(compute.MockResponse{Content: "Draft ready."})
	calls, forbidden := 0, 0
	n, _ := bootTeamTaskNode(t, auditTaskConfig(t), provider, &calls, &forbidden)
	ctx := t.Context()
	if _, err := n.botSvc.Put(ctx, &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	const origin = "private-bot-chat-turn"
	task, err := n.startBotChatTask(ctx, turn.Request{BotID: "worker", Channel: "bot", ChannelID: "worker", TurnID: origin, Claims: &types.Claims{UserID: "alice"}, Message: "Draft the report."})
	if err != nil {
		t.Fatal(err)
	}
	items, err := n.inboxSvc.List(ctx, "worker", memory.InboxFilter{})
	if err != nil || len(items) != 1 {
		t.Fatalf("expected one persisted inbox item: %v, %v", items, err)
	}
	item := items[0]
	if item.Sender != "operator" || item.Kind != pb.InboxKind_INBOX_KIND_TASK || item.OriginTurnId != origin || item.TaskId == "" || item.TaskId != task.Id || task.TurnId != origin {
		t.Fatalf("incorrect inbox linkage: item=%v task=%v", item, task)
	}
}
