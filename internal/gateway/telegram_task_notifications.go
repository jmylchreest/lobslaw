package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type telegramTaskNotice struct {
	TaskID           string
	Revision         uint64
	MessageID        int64
	DetailsMessageID int64
}

type telegramTaskNoticeState struct {
	Owner     string
	Decisions map[string]telegramTaskNotice
}

func (h *TelegramHandler) loadTaskNotices(ctx context.Context, chat int64, owner string) (*telegramTaskNoticeState, error) {
	if pending := h.taskNoticePending[h.notificationStateKey(chat)]; pending != nil {
		if pending.Owner == owner {
			if err := h.commitTaskNotices(ctx, chat, pending); err != nil {
				return nil, err
			}
			return pending, nil
		}
		delete(h.taskNoticePending, h.notificationStateKey(chat))
	}
	raw, err := h.cfg.ChannelState.Get(ctx, telegramTaskNoticeChannel, h.notificationStateKey(chat))
	if err != nil && !errors.Is(err, types.ErrNotFound) {
		return nil, err
	}
	state := &telegramTaskNoticeState{Owner: owner, Decisions: map[string]telegramTaskNotice{}}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, state); err != nil {
			return nil, err
		}
		if state.Owner != owner {
			fresh := &telegramTaskNoticeState{Owner: owner, Decisions: map[string]telegramTaskNotice{}}
			if err := h.commitTaskNotices(ctx, chat, fresh); err != nil {
				return nil, err
			}
			return fresh, nil
		}
		if state.Decisions == nil {
			return nil, errors.New("invalid Telegram task notice state")
		}
	}
	return state, nil
}

func (h *TelegramHandler) commitTaskNotices(ctx context.Context, chat int64, state *telegramTaskNoticeState) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	commit, cancel := context.WithTimeout(context.WithoutCancel(ctx), telegramTaskNoticeCommitTimeout)
	defer cancel()
	if h.taskNoticePending == nil {
		h.taskNoticePending = map[string]*telegramTaskNoticeState{}
	}
	key := h.notificationStateKey(chat)
	h.taskNoticePending[key] = state
	if err := h.cfg.ChannelState.Put(commit, telegramTaskNoticeChannel, key, raw); err != nil {
		return err
	}
	delete(h.taskNoticePending, key)
	return nil
}

// WakeTaskDecisions coalesces local state changes; polling covers remote changes and missed wakes.
func (h *TelegramHandler) WakeTaskDecisions() {
	select {
	case h.taskDecisionWake <- struct{}{}:
	default:
	}
}

// TaskDecisionsEnabled reports whether owner-bound, durable decision delivery is wired.
func (h *TelegramHandler) TaskDecisionsEnabled() bool {
	return h.cfg.TaskApprovals != nil && h.cfg.Prompts != nil && h.cfg.ChannelState != nil && len(h.cfg.NotificationRecipients) > 0
}

func (h *TelegramHandler) waitingTaskDecisions(ctx context.Context, owner string) (map[string]*pb.TaskApprovalRecord, error) {
	waiting := map[string]*pb.TaskApprovalRecord{}
	for after := ""; ; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := h.cfg.TaskApprovals.ListTaskApproval(ctx, &pb.ListTaskApprovalRequest{Owner: owner, AfterId: after, WaitingOnly: true, Limit: types.MaxTaskApprovalListLimit})
		if err != nil {
			return nil, fmt.Errorf("telegram: list task decisions: %w", err)
		}
		for _, task := range page.GetRecords() {
			if task.GetOwner() == owner && task.GetState() == pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING {
				waiting[task.Id] = task
			}
		}
		if page.GetNextAfterId() == "" {
			break
		}
		if page.NextAfterId <= after {
			return nil, errors.New("telegram task decision cursor did not advance")
		}
		after = page.NextAfterId
	}
	return waiting, nil
}

// shouldHoldNotifications reports whether the owner's quiet period blocks delivery.
func (h *TelegramHandler) shouldHoldNotifications(owner string) bool {
	return h.cfg.NotificationHold != nil && h.cfg.NotificationHold(owner, time.Now())
}

// withdrawStaleDecisions edits away decisions that are no longer waiting, dropping them from state.
// stop is true when dispatch must halt entirely: context ended (err set) or gate lost ownership (err nil).
func (h *TelegramHandler) withdrawStaleDecisions(ctx context.Context, chat int64, owner string, waiting map[string]*pb.TaskApprovalRecord, state *telegramTaskNoticeState) (errs []error, stop bool, err error) {
	for id, receipt := range state.Decisions {
		if strings.HasPrefix(id, "prompt:") {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, true, err
		}
		if h.cfg.Gate != nil && !h.cfg.Gate.Owned("telegram-notifications") {
			return nil, true, nil
		}
		if task := waiting[receipt.TaskID]; task != nil && task.Revision == receipt.Revision {
			continue
		}
		body := map[string]any{"chat_id": chat, "message_id": receipt.MessageID, "text": "This task decision is no longer waiting. Use /tasks for current decisions.", "reply_markup": map[string]any{"inline_keyboard": [][]map[string]string{}}}
		if receipt.MessageID != 0 {
			if bodyErr := h.botPost(ctx, "editMessageText", body); bodyErr != nil {
				errs = append(errs, bodyErr)
				continue
			}
		}

		delete(state.Decisions, id)
		if commitErr := h.commitTaskNotices(ctx, chat, state); commitErr != nil {
			return nil, true, commitErr
		}
	}
	return errs, false, nil
}

func (h *TelegramHandler) dispatchTaskDecisions(ctx context.Context, chat int64, owner string) error {
	if chat <= 0 || !strings.HasPrefix(owner, "user:") {
		return errors.New("telegram task decisions require a bound private chat")
	}
	state, err := h.loadTaskNotices(ctx, chat, owner)
	if err != nil {
		return err
	}
	waiting, err := h.waitingTaskDecisions(ctx, owner)
	if err != nil {
		return err
	}
	errs, stop, err := h.withdrawStaleDecisions(ctx, chat, owner, waiting, state)
	if stop || err != nil {
		return err
	}
	deliverErrs, stop, err := h.deliverWaitingDecisions(ctx, chat, owner, waiting, state)
	if stop || err != nil {
		return err
	}
	if err := h.clearTaskDeliveryFailures(ctx, chat, owner, waiting, state); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(append(errs, deliverErrs...)...)
}

// deliverWaitingDecisions sends notifications for decisions still waiting, respecting quiet hours.
func (h *TelegramHandler) deliverWaitingDecisions(ctx context.Context, chat int64, owner string, waiting map[string]*pb.TaskApprovalRecord, state *telegramTaskNoticeState) (errs []error, stop bool, err error) {
	for id, task := range waiting {
		if h.shouldHoldNotifications(owner) {
			break
		}
		key := fmt.Sprintf("%s:%d", id, task.Revision)
		if receipt := state.Decisions[key]; receipt.MessageID != 0 {
			continue
		}
		retryKey := h.notificationStateKey(chat) + "/decision/" + key
		h.notificationMu.Lock()
		retry := h.notificationRetry[retryKey]
		h.notificationMu.Unlock()
		if time.Now().Before(retry) {
			continue
		}
		// Recheck after the paged scan, which may have raced a console decision or expiry.
		current, err := h.cfg.TaskApprovals.GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Owner: owner, Id: id})
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if current.GetRecord().GetRevision() != task.Revision || current.GetRecord().GetState() != pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING || current.GetRecord().GetOwner() != owner {
			continue
		}
		if err := ctx.Err(); err != nil {
			return errs, true, err
		}
		if h.cfg.Gate != nil && !h.cfg.Gate.Owned("telegram-notifications") {
			return errs, true, nil
		}
		if h.shouldHoldNotifications(owner) {
			break
		}
		receipt := state.Decisions[key]
		receipt.TaskID, receipt.Revision = id, task.Revision
		save := func() error {
			state.Decisions[key] = receipt
			if err := h.commitTaskNotices(ctx, chat, state); err != nil {
				return err
			}
			if h.shouldHoldNotifications(owner) {
				return errNoticeHeld
			}
			return nil
		}
		messageID, err := h.sendTaskReviewDelivery(ctx, chat, strings.TrimPrefix(owner, "user:"), current.Record, &receipt, save)
		if err != nil {
			if errors.Is(err, errNoticeHeld) {
				break
			}
			h.backOffDecision(retryKey)
			errs = append(errs, err)
			continue
		}
		h.notificationMu.Lock()
		delete(h.notificationRetry, retryKey)
		delete(h.decisionFailures, retryKey)
		h.notificationMu.Unlock()
		if messageID <= 0 {
			errs = append(errs, errors.New("telegram task decision has no delivery receipt"))
			continue
		}
		receipt.MessageID = messageID
		state.Decisions[key] = receipt
		if err := h.commitTaskNotices(ctx, chat, state); err != nil {
			return errs, true, err
		}
		h.log.Info("telegram: task decision delivered", "task_id", id, "revision", task.Revision, "chat_id", chat)
	}
	return errs, false, nil
}

// clearTaskDeliveryFailures retires warnings only after delivery or a complete waiting scan.
func (h *TelegramHandler) clearTaskDeliveryFailures(ctx context.Context, chat int64, owner string, waiting map[string]*pb.TaskApprovalRecord, state *telegramTaskNoticeState) error {
	listing, ok := h.cfg.Prompts.(PromptListing)
	if !ok {
		return nil
	}
	prompts, err := listing.List()
	if err != nil {
		return err
	}
	for _, p := range prompts {
		if err := ctx.Err(); err != nil {
			return err
		}
		if p.Action != taskReviewAction || !p.DeliveryFailed || p.ChannelID != strconv.FormatInt(chat, 10) || canonicalUserPrincipal(p.RaisedFor) != owner || (!p.ExpiresAt.IsZero() && time.Now().After(p.ExpiresAt)) {
			continue
		}
		var target taskReviewTarget
		if err := json.Unmarshal([]byte(p.Resource), &target); err != nil {
			return fmt.Errorf("telegram: decode failed task notice: %w", err)
		}
		task := waiting[target.ID]
		if task != nil && state.Decisions[fmt.Sprintf("%s:%d", task.Id, task.Revision)].MessageID == 0 {
			continue
		}
		if err := listing.SetDeliveryFailed(p.ID, false); err != nil {
			return err
		}
		if task == nil {
			if err := h.cfg.Prompts.Resolve(p.ID, PromptDenied, PromptScopeOnce); err != nil && !errors.Is(err, ErrPromptResolved) {
				return err
			}
		}
	}
	return nil
}

// backOffDecision lets one failed send retry on the next tick, then waits from two minutes, doubling to an hour, so a blocked chat does not raise a prompt every tick.
func (h *TelegramHandler) backOffDecision(key string) {
	h.notificationMu.Lock()
	defer h.notificationMu.Unlock()
	if h.decisionFailures == nil {
		h.decisionFailures = make(map[string]int)
	}
	if h.notificationRetry == nil {
		h.notificationRetry = make(map[string]time.Time)
	}
	h.decisionFailures[key]++
	if n := h.decisionFailures[key]; n > 1 {
		h.notificationRetry[key] = time.Now().Add(min(decisionRetryFirst<<min(n-2, 5), decisionRetryMax))
	}
}
