package gateway

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

func (h *TelegramHandler) promptDecisionsEnabled() bool {
	_, ok := h.cfg.Prompts.(PromptListing)
	return ok && h.cfg.ChannelState != nil && len(h.cfg.NotificationRecipients) > 0
}

func (h *TelegramHandler) dispatchPromptDecisions(ctx context.Context, chat int64, owner string) error {
	if chat <= 0 || !strings.HasPrefix(owner, "user:") {
		return errors.New("telegram: decision needs an owner-bound private chat")
	}
	prompts, err := h.cfg.Prompts.(PromptListing).List()
	if err != nil {
		return fmt.Errorf("telegram: list confirmations: %w", err)
	}
	state, err := h.loadTaskNotices(ctx, chat, owner)
	if err != nil {
		return err
	}
	live := map[string]*Prompt{}
	for _, p := range prompts {
		if p.TurnID != "" && canonicalUserPrincipal(p.RaisedFor) == owner && p.RaisedFor != types.AnonymousUserID && pendingPrompt(p) {
			live["prompt:"+p.ID] = p
		}
	}
	errs, err := h.withdrawPromptDecisions(ctx, chat, live, state)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, p := range live {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(errs, err)...)
		}
		if h.cfg.Gate != nil && !h.cfg.Gate.Owned("telegram-notifications") {
			break
		}
		if err := h.deliverPromptDecision(ctx, chat, owner, p, state); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Failed edits must not prevent the owner receiving a newer approval.
func (h *TelegramHandler) withdrawPromptDecisions(ctx context.Context, chat int64, live map[string]*Prompt, state *telegramTaskNoticeState) ([]error, error) {
	var errs []error
	for key, receipt := range state.Decisions {
		if !strings.HasPrefix(key, "prompt:") || live[key] != nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return errs, err
		}
		if h.cfg.Gate != nil && !h.cfg.Gate.Owned("telegram-notifications") {
			break
		}
		if receipt.MessageID != 0 {
			if err := h.botPost(ctx, "editMessageText", map[string]any{"chat_id": chat, "message_id": receipt.MessageID, "text": "This approval is no longer waiting. If it expired or the work stopped, open the conversation and send your request again.", "reply_markup": map[string]any{"inline_keyboard": [][]map[string]string{}}}); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		delete(state.Decisions, key)
		if err := h.commitTaskNotices(ctx, chat, state); err != nil {
			return errs, err
		}
	}
	return errs, nil
}

func (h *TelegramHandler) deliverPromptDecision(ctx context.Context, chat int64, owner string, p *Prompt, state *telegramTaskNoticeState) error {
	key := "prompt:" + p.ID
	if state.Decisions[key].MessageID != 0 {
		if p.DeliveryFailed {
			return h.recordPromptDelivered(ctx, p.ID, owner)
		}
		return nil
	}
	current, err := h.cfg.Prompts.Get(p.ID)
	if err != nil {
		return err
	}
	if current.RaisedFor == "" || current.RaisedFor == types.AnonymousUserID || canonicalUserPrincipal(current.RaisedFor) != owner || !pendingPrompt(current) {
		return nil
	}
	text := "Your approval is needed.\n" + current.Reason
	if current.Resource != "" {
		resource := current.Resource
		if current.Action == "tool:exposed_turn" {
			resource = strings.ReplaceAll(resource, "_", " ")
		}
		text += "\nAction: " + resource
	}
	buttons := []map[string]string{{"text": "Approve", "callback_data": "decision:approve:" + p.ID}, {"text": "Deny", "callback_data": "decision:deny:" + p.ID}}
	if len(text) > reviewInlineBytes || (current.Channel != "rest" && current.Channel != botChannel && current.Channel != "telegram") {
		buttons = nil
		text = "Your approval is needed. Open Requests in the console to review the full request, or answer in its original conversation."
		if h.cfg.ConsoleURL != "" {
			buttons = append(buttons, map[string]string{"text": "Open Requests", "url": strings.TrimRight(h.cfg.ConsoleURL, "/") + "/approvals"})
		}
	}
	id, err := h.sendTaskButtons(ctx, chat, text, buttons...)
	if err != nil {
		h.log.Warn("telegram: approval delivery failed", "prompt_id", p.ID, "chat_id", chat, "err", err)
		return errors.Join(err, promptDeliveryFailure(h.cfg.Prompts, p.ID, true))
	}
	state.Decisions[key] = telegramTaskNotice{TaskID: p.ID, MessageID: id}
	if err := h.commitTaskNotices(ctx, chat, state); err != nil {
		return err
	}
	return h.recordPromptDelivered(ctx, p.ID, owner)
}

// handleOwnerDecision only grants this invocation; wider grants stay on their original channel.
func (h *TelegramHandler) handleOwnerDecision(ctx context.Context, q *tgCallbackQuery) {
	if h.cfg.Prompts == nil || q.From == nil || q.Message == nil || isSharedChat(q.Message.Chat) || q.Message.Chat.ID != q.From.ID {
		return
	}
	parts := strings.Split(q.Data, ":")
	if len(parts) != 3 || (parts[1] != "approve" && parts[1] != "deny") {
		return
	}
	if _, ok := h.resolveScope(q.From); !ok {
		return
	}
	user := h.principalFor(ctx, q.From)
	if h.cfg.NotificationRecipients[q.Message.Chat.ID] != canonicalUserPrincipal(user) {
		return
	}
	p, err := h.cfg.Prompts.Get(parts[2])
	if err != nil || p.RaisedFor == "" || p.RaisedFor == types.AnonymousUserID || p.RaisedFor != user || p.TurnID == "" || !pendingPrompt(p) {
		return
	}
	if p.Channel == "telegram" {
		copy := *q
		copy.Data = "prompt:" + parts[1] + ":" + p.ID
		h.handleCallbackQuery(ctx, &copy)
		return
	}
	if p.Channel != "rest" && p.Channel != botChannel {
		return
	}
	decision := PromptDenied
	if parts[1] == "approve" {
		decision = PromptApproved
	}
	if err := h.cfg.Prompts.Resolve(p.ID, decision, PromptScopeOnce); err != nil {
		h.log.Warn("telegram: owner decision failed", "prompt_id", p.ID, "err", err)
		h.answerCallback(q, "The decision could not be recorded. Check Requests in the console.")
		return
	}
	h.answerCallback(q, "Your decision has been recorded.")
	h.WakeTaskDecisions()
}

// A working binding cannot hide another bound channel's failed delivery.
func (h *TelegramHandler) recordPromptDelivered(ctx context.Context, id, owner string) error {
	for chat, recipient := range h.cfg.NotificationRecipients {
		if recipient != owner {
			continue
		}
		state, err := h.loadTaskNotices(ctx, chat, owner)
		if err != nil {
			return err
		}
		if state.Decisions["prompt:"+id].MessageID == 0 {
			return nil
		}
	}
	return promptDeliveryFailure(h.cfg.Prompts, id, false)
}
