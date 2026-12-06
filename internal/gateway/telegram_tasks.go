package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type taskReviewTarget struct {
	ID       string `json:"id"`
	Owner    string `json:"owner"`
	Revision uint64 `json:"revision"`
}

func (h *TelegramHandler) registerTaskCommand() {
	if h.cfg.TaskApprovals == nil || h.cfg.Prompts == nil {
		return
	}
	h.commands.Register(&Command{Name: "tasks", Summary: "review waiting tasks in private", Handler: func(ctx context.Context, req CommandRequest) (string, error) {
		chatID, err := strconv.ParseInt(req.Session.ChannelID, 10, 64)
		if err != nil {
			return "", fmt.Errorf("task review chat: %w", err)
		}
		if err := h.listTasks(ctx, chatID, req.Claims.UserID, strings.TrimSpace(req.Args)); err != nil {
			return "", err
		}
		return "Use /tasks to reopen your waiting tasks.", nil
	}})
}

func (h *TelegramHandler) listTasks(ctx context.Context, chatID int64, userID, after string) error {
	owner := canonicalUserPrincipal(userID)
	page, err := h.cfg.TaskApprovals.ListTaskApproval(ctx, &pb.ListTaskApprovalRequest{Owner: owner, Limit: telegramTaskPageSize, AfterId: after})
	if err != nil {
		return fmt.Errorf("list task approvals: %w", err)
	}
	waiting := 0
	for _, task := range page.Records {
		if task.Owner != owner || task.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING {
			continue
		}
		if err := h.sendTaskReview(ctx, chatID, userID, task); err != nil {
			return err
		}
		waiting++
	}
	text := "End of this task page."
	if waiting == 0 {
		text = "No waiting tasks on this page."
	}
	if page.NextAfterId != "" {
		text += " Next page: /tasks " + page.NextAfterId
	}
	return h.learnedPost(ctx, "sendMessage", map[string]any{"chat_id": chatID, "text": text})
}

func (h *TelegramHandler) sendTaskReview(ctx context.Context, chatID int64, userID string, task *pb.TaskApprovalRecord) error {
	target, err := json.Marshal(taskReviewTarget{ID: task.Id, Owner: task.Owner, Revision: task.Revision})
	if err != nil {
		return fmt.Errorf("encode task review: %w", err)
	}
	ttl := h.cfg.ConfirmationTTL
	if ttl <= 0 {
		ttl = DefaultPromptTTL
	}
	remaining := time.Until(task.GetExpiresAt().AsTime())
	if remaining <= 0 {
		return nil
	}
	ttl = min(ttl, remaining)
	op := task.GetOperation()
	details := fmt.Sprintf("Task %s (%s), revision %d\n%s\n%s: %s", task.Id, task.Actor, task.Revision, op.GetSummary(), op.GetAction(), op.GetResource())
	// Buttons follow the complete details, so nothing is approved unread.
	if len(details) <= learnedInlineBytes {
		err = h.learnedPost(ctx, "sendMessage", map[string]any{"chat_id": chatID, "text": details})
	} else {
		err = h.sendLearnedDocument(ctx, chatID, details)
	}
	if err != nil {
		return err
	}
	p, err := h.cfg.Prompts.Create(NewPrompt{Action: taskReviewAction, Resource: string(target), Channel: "telegram", ChannelID: strconv.FormatInt(chatID, 10), RaisedFor: userID, TTL: ttl})
	if err != nil {
		return fmt.Errorf("create task review: %w", err)
	}
	text := fmt.Sprintf("Decide task %s, revision %d. Approve this invocation once, or deny the task.", task.Id, task.Revision)
	buttons := []map[string]string{}
	if op.GetRequiresBudgetExtension() {
		text = fmt.Sprintf("Task %s, revision %d, needs a budget extension, which needs the console or the REST API. You can deny it here.", task.Id, task.Revision)
	} else {
		buttons = append(buttons, map[string]string{"text": "Approve", "callback_data": "task:approve:" + p.ID})
	}
	buttons = append(buttons, map[string]string{"text": "Deny", "callback_data": "task:deny:" + p.ID})
	return h.learnedPost(ctx, "sendMessage", map[string]any{"chat_id": chatID, "text": text, "reply_markup": map[string]any{"inline_keyboard": [][]map[string]string{buttons}}})
}

func (h *TelegramHandler) handleTaskCallback(ctx context.Context, q *tgCallbackQuery) {
	if h.cfg.TaskApprovals == nil || h.cfg.Prompts == nil || q.From == nil || q.Message == nil {
		return
	}
	parts := strings.SplitN(q.Data, ":", 3)
	if len(parts) != 3 || !h.mayResolve(ctx, parts[2], q) {
		return
	}
	if isSharedChat(q.Message.Chat) || q.Message.Chat.ID != q.From.ID {
		h.answerCallback(q, "Review tasks in a private chat with the bot.")
		return
	}
	scope, ok := h.resolveScope(q.From)
	if !ok {
		h.answerCallback(q, "You are not authorised to review tasks.")
		return
	}
	claims := &types.Claims{UserID: h.principalFor(ctx, q.From), Scope: scope}
	claims.Roles = h.rolesFor(claims.UserID)
	if h.cfg.CommandAuthorizer == nil || !h.cfg.CommandAuthorizer.AllowsCommand(ctx, claims, "tasks") {
		h.answerCallback(q, "You are not authorised to review tasks.")
		return
	}
	if err := h.decideTaskCallback(ctx, q, claims.UserID, parts[1], parts[2]); err != nil {
		h.log.Warn("telegram: task decision failed", "err", err)
		h.answerCallback(q, taskDecisionFailureReply(err))
		return
	}
	h.answerCallback(q, "Task decision recorded. Use /tasks to see the current state.")
}

func (h *TelegramHandler) decideTaskCallback(ctx context.Context, q *tgCallbackQuery, userID, verb, id string) error {
	p, err := h.cfg.Prompts.Get(id)
	if err != nil {
		return err
	}
	owner := canonicalUserPrincipal(userID)
	if p.Action != taskReviewAction || p.Channel != "telegram" || p.ChannelID != strconv.FormatInt(q.Message.Chat.ID, 10) || canonicalUserPrincipal(p.RaisedFor) != owner {
		return status.Error(codes.PermissionDenied, "this task review was not addressed to you")
	}
	if !time.Now().Before(p.ExpiresAt) {
		return ErrPromptExpired
	}
	if p.Decision != PromptPending {
		return ErrPromptResolved
	}
	var target taskReviewTarget
	if err := json.Unmarshal([]byte(p.Resource), &target); err != nil {
		return fmt.Errorf("decode task review: %w", err)
	}
	if target.Owner != owner || target.ID == "" || target.Revision == 0 {
		return status.Error(codes.PermissionDenied, "invalid task review owner or target")
	}
	current, err := h.cfg.TaskApprovals.GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Id: target.ID, Owner: owner})
	if err != nil {
		return err
	}
	task := current.GetRecord()
	if task.GetOwner() != owner {
		return status.Error(codes.PermissionDenied, "this task is not yours")
	}
	if task.GetRevision() != target.Revision || task.GetState() != pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING {
		return status.Error(codes.Aborted, "task changed")
	}
	choice, decision := pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_DENY, PromptDenied
	switch verb {
	case "approve":
		if task.GetOperation().GetRequiresBudgetExtension() {
			return status.Error(codes.FailedPrecondition, "budget extension required")
		}
		choice, decision = pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_ONCE, PromptApproved
	case "deny":
	default:
		return status.Error(codes.InvalidArgument, "unknown task decision")
	}
	if err := h.cfg.Prompts.Resolve(id, decision, PromptScopeOnce); err != nil {
		return err
	}
	_, err = h.cfg.TaskApprovals.DecideTaskApproval(ctx, &pb.DecideTaskApprovalRequest{Id: target.ID, Owner: owner, Revision: target.Revision, Choice: choice})
	return err
}

func taskDecisionFailureReply(err error) string {
	switch status.Code(err) {
	case codes.Aborted:
		return "This task has changed; this button is stale. Reopen /tasks before deciding."
	case codes.PermissionDenied, codes.NotFound:
		return "This task review is unavailable or was not addressed to you. Reopen /tasks."
	case codes.FailedPrecondition:
		return "This task cannot be decided here. Budget extensions need the console or the REST API; reopen /tasks for current options."
	default:
		return "Task decision could not be recorded. The prompt may have expired or already been closed; reopen /tasks."
	}
}
