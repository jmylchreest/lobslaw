package gateway

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	logfilter "github.com/jmylchreest/slog-logfilter"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jmylchreest/lobslaw/internal/logging"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

const (
	taskReviewAction           = "task:review"
	telegramTaskPageSize int32 = 8
	hiddenTaskNote             = "Part of this request is hidden here. Open it in the console to see what will run."
)

var (
	errTaskChanged     = errors.New("task changed since this button was sent")
	errTaskNeedsBudget = errors.New("task needs a budget extension")
)

// taskReviewTarget pins a button to the task revision it was offered for.
type taskReviewTarget struct {
	ID       string `json:"id"`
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
		out, err := h.listTasks(ctx, chatID, req.Claims.UserID, strings.TrimSpace(req.Args))
		if err != nil {
			h.log.Warn("telegram: task review unavailable", "err", err)
			return "", errors.New("task decisions are unavailable; try /tasks again")
		}
		return out, nil
	}})
}

// listTasks sends a review for each waiting task on the page and returns the page footer.
func (h *TelegramHandler) listTasks(ctx context.Context, chatID int64, userID, after string) (string, error) {
	waiting, err := h.waitingTaskDecisions(ctx, canonicalUserPrincipal(userID))
	if err != nil {
		return "", err
	}
	tasks := make([]*pb.TaskApprovalRecord, 0, len(waiting))
	for _, task := range waiting {
		if after == "" || task.Id < after {
			tasks = append(tasks, task)
		}
	}
	slices.SortFunc(tasks, func(a, b *pb.TaskApprovalRecord) int { return cmp.Compare(b.Id, a.Id) })
	footer := "No waiting tasks."
	if len(tasks) > 0 {
		footer = "Use /tasks to reopen your waiting tasks."
	}
	if len(tasks) > int(telegramTaskPageSize) {
		tasks = tasks[:telegramTaskPageSize]
		footer += " Next page: /tasks " + tasks[len(tasks)-1].Id
	}
	for _, task := range tasks {
		if err := h.sendTaskReview(ctx, chatID, userID, task); err != nil {
			return "", err
		}
	}
	return footer, nil
}

// sharedTaskText is for readers beyond the owner's own page.
func sharedTaskText(op *pb.TaskOperation) (summary, resource string, hidden bool) {
	summary, resource = sharedText(op.GetSummary()), sharedText(op.GetResource())
	return summary, resource, op.GetHasHiddenParts() || summary != op.GetSummary() || resource != op.GetResource()
}

// sharedText applies the log rule, with marks read as values.
func sharedText(text string) string {
	const hidden = "value-hidden-"
	text = logging.SanitizeText(strings.ReplaceAll(text, logfilter.Redaction, hidden))
	return strings.ReplaceAll(text, hidden, logfilter.Redaction)
}

func (h *TelegramHandler) sendTaskReview(ctx context.Context, chatID int64, userID string, task *pb.TaskApprovalRecord) error {
	_, err := h.sendTaskReviewMessage(ctx, chatID, userID, task)
	return err
}

func (h *TelegramHandler) sendTaskReviewMessage(ctx context.Context, chatID int64, userID string, task *pb.TaskApprovalRecord) (int64, error) {
	return h.sendTaskReviewDelivery(ctx, chatID, userID, task, &telegramTaskNotice{}, func() error { return nil })
}

func (h *TelegramHandler) sendTaskReviewDelivery(ctx context.Context, chatID int64, userID string, task *pb.TaskApprovalRecord, receipt *telegramTaskNotice, save func() error) (int64, error) {
	// A button must not outlive the task it decides.
	// Task reviews remain usable until expiry; every tap also checks the task revision.
	ttl := time.Until(task.GetExpiresAt().AsTime())
	if ttl <= 0 {
		return 0, nil
	}
	op := task.GetOperation()
	summary, resource, hidden := sharedTaskText(op)
	action := op.GetAction()
	if action == "tool:exposed_turn" {
		action, resource = "Action", strings.ReplaceAll(resource, "_", " ")
	}
	details := fmt.Sprintf("Task %s (%s), revision %d\n%s\n%s: %s", task.Id, task.Actor, task.Revision, summary, action, resource)
	// Repeated beside the buttons, as long details arrive as a file.
	note := ""
	if hidden {
		note = "\n" + hiddenTaskNote
	}
	details += note
	if len(details) > reviewInlineBytes {
		if receipt.DetailsMessageID == 0 {
			id, err := h.sendReviewTextMessage(ctx, chatID, details, "Complete task details.", "task-review.txt")
			if err != nil {
				return 0, err
			}
			receipt.DetailsMessageID = id
			if err := save(); err != nil {
				return 0, err
			}
		}
		details = ""
	} else {
		details += "\n\n"
		note = ""
	}
	target, err := json.Marshal(taskReviewTarget{ID: task.Id, Revision: task.Revision})
	if err != nil {
		return 0, fmt.Errorf("encode task review: %w", err)
	}
	p, err := h.cfg.Prompts.Create(NewPrompt{Action: taskReviewAction, Resource: string(target), Channel: "telegram", ChannelID: strconv.FormatInt(chatID, 10), RaisedFor: userID, TTL: ttl})
	if err != nil {
		return 0, fmt.Errorf("create task review: %w", err)
	}
	deny := map[string]string{"text": "Deny", "callback_data": "task:deny:" + p.ID}
	var id int64
	if op.GetRequiresBudgetExtension() {
		id, err = h.sendTaskButtons(ctx, chatID, details+fmt.Sprintf("Task %s needs a budget extension, which needs the console or the REST API. You can deny it here.", task.Id)+note, deny)
	} else {
		approve := map[string]string{"text": "Approve", "callback_data": "task:approve:" + p.ID}
		id, err = h.sendTaskButtons(ctx, chatID, details+fmt.Sprintf("Decide task %s, revision %d: approve this invocation once, or deny the task.", task.Id, task.Revision)+note, approve, deny)
	}
	if err != nil {
		h.log.Warn("telegram: task approval delivery failed", "task_id", task.Id, "err", err)
		if _, ok := h.cfg.Prompts.(PromptListing); ok {
			if flagErr := promptDeliveryFailure(h.cfg.Prompts, p.ID, true); flagErr != nil {
				h.log.Warn("telegram: recording task approval delivery failure", "err", flagErr)
			}
		}
		if closeErr := h.cfg.Prompts.Resolve(p.ID, PromptDenied, PromptScopeOnce); closeErr != nil {
			h.log.Warn("telegram: failed review prompt could not be closed", "err", closeErr)
		}
	}
	return id, err
}

func (h *TelegramHandler) sendTaskButtons(ctx context.Context, chatID int64, text string, buttons ...map[string]string) (int64, error) {
	body := map[string]any{"chat_id": chatID, "text": text}
	if len(buttons) > 0 {
		body["reply_markup"] = map[string]any{"inline_keyboard": [][]map[string]string{buttons}}
	}
	raw, err := json.Marshal(withoutLinkPreview("sendMessage", body))
	if err != nil {
		return 0, err
	}
	return h.botRequestMessage(ctx, "sendMessage", "application/json", bytes.NewReader(raw))
}

func (h *TelegramHandler) handleTaskCallback(ctx context.Context, q *tgCallbackQuery) {
	if h.cfg.TaskApprovals == nil || h.cfg.Prompts == nil || q.From == nil || q.Message == nil {
		return
	}
	rest, _ := strings.CutPrefix(q.Data, "task:")
	verb, id, ok := strings.Cut(rest, ":")
	if !ok || !h.mayResolve(ctx, id, q) {
		return
	}
	claims, ok := h.reviewerClaims(ctx, q, "tasks", "tasks")
	if !ok {
		return
	}
	if err := h.decideTask(ctx, q.Message.Chat.ID, claims.UserID, verb, id); err != nil {
		h.log.Warn("telegram: task decision failed", "err", err)
		h.answerCallback(q, taskDecisionFailureReply(err))
		return
	}
	h.answerCallback(q, "Task decision recorded. Use /tasks to see the current state.")
}

func (h *TelegramHandler) decideTask(ctx context.Context, chatID int64, userID, verb, promptID string) error {
	p, err := h.pendingReview(promptID, chatID, userID)
	if err != nil {
		return err
	}
	if p.Action != taskReviewAction {
		return errReviewNotYours
	}
	var target taskReviewTarget
	if err := json.Unmarshal([]byte(p.Resource), &target); err != nil {
		return fmt.Errorf("decode task review: %w", err)
	}
	owner := canonicalUserPrincipal(userID)
	current, err := h.cfg.TaskApprovals.GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Id: target.ID, Owner: owner})
	if err != nil {
		return err
	}
	task := current.GetRecord()
	if task.GetRevision() != target.Revision || task.GetState() != pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING {
		return errTaskChanged
	}
	var choice pb.TaskApprovalChoice
	var decision PromptDecision
	switch verb {
	case "approve":
		if task.GetOperation().GetRequiresBudgetExtension() {
			return errTaskNeedsBudget
		}
		choice, decision = pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_ONCE, PromptApproved
	case "deny":
		choice, decision = pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_DENY, PromptDenied
	default:
		return fmt.Errorf("unknown task decision %q", verb)
	}
	if _, err := h.cfg.TaskApprovals.DecideTaskApproval(ctx, &pb.DecideTaskApprovalRequest{Id: target.ID, Owner: owner, Revision: target.Revision, Choice: choice}); err != nil {
		return err
	}
	// The durable revision fences duplicate taps; a failed decision must leave its prompt usable.
	if err := h.cfg.Prompts.Resolve(promptID, decision, PromptScopeOnce); err != nil {
		h.log.Warn("telegram: decided task prompt could not be closed", "err", err)
	}
	return nil
}

func taskDecisionFailureReply(err error) string {
	switch code := status.Code(err); {
	case errors.Is(err, errTaskChanged), code == codes.Aborted:
		return "This task has changed; this button is stale. Reopen /tasks before deciding."
	case errors.Is(err, errTaskNeedsBudget):
		return "This task cannot be decided here. Budget extensions need the console or the REST API; reopen /tasks for current options."
	case errors.Is(err, errReviewNotYours), code == codes.PermissionDenied, code == codes.NotFound:
		return "This task review is unavailable or was not addressed to you. Reopen /tasks."
	default:
		return "Task decision could not be recorded. The prompt may have expired or already been closed; reopen /tasks."
	}
}
