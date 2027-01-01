package gateway

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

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
			p, err := h.cfg.Prompts.Get(strings.TrimPrefix(key, "prompt:"))
			if err != nil && !errors.Is(err, ErrPromptNotFound) {
				errs = append(errs, err)
				continue
			}
			if err := h.botPost(ctx, "editMessageText", map[string]any{"chat_id": chat, "message_id": receipt.MessageID, "text": withdrawnPromptText(p), "reply_markup": map[string]any{"inline_keyboard": [][]map[string]string{}}}); err != nil {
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
	text := h.promptDecisionText(ctx, current)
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
	h.answerCallback(q, promptDecisionAnswer(p, decision))
	h.WakeTaskDecisions()
}

func promptActionLabel(p *Prompt) string {
	tool := p.Resource
	if name, ok := strings.CutPrefix(p.Action, "tool:"); ok && name != "exposed_turn" && name != "exec" {
		tool = name
	}
	switch tool {
	case "commitment_create":
		return "set a reminder"
	case "schedule_create":
		return "set up a schedule"
	case "watch_create":
		return "set up a watch"
	case "notify", "notify_telegram":
		return "send a message"
	case "fetch_url":
		return "read a web page"
	case "web_search":
		return "search the web"
	case "write_file":
		return "write a file"
	case "edit_file":
		return "edit a file"
	case "shell_command":
		return "run a shell command"
	case "":
		return "continue this task"
	default:
		return strings.ReplaceAll(tool, "_", " ")
	}
}

func (h *TelegramHandler) promptDecisionText(ctx context.Context, p *Prompt) string {
	name := "Your assistant"
	botID := ""
	if p.Channel == botChannel {
		botID = p.SessionID
	} else if p.Continuation != nil {
		botID = p.Continuation.Request.BotID
	}
	if botID != "" && h.cfg.Bots != nil {
		if bot, err := h.cfg.Bots.Get(ctx, botID); err == nil && bot.GetOwner() == canonicalUserPrincipal(p.RaisedFor) && strings.TrimSpace(bot.GetDisplayName()) != "" {
			name = strings.Join(strings.Fields(bot.DisplayName), " ")
		}
	}
	if preview := p.Preview; preview != nil {
		text := name + " wants to " + preview.Label + " " + preview.Target
		if preview.Body != "" {
			text += "\n> " + strings.ReplaceAll(preview.Body, "\n", "\n> ")
		}
		for _, field := range preview.Fields {
			text += "\n" + field.Label + ": " + field.Value
		}
		return text
	}
	text := name + " wants to " + promptActionLabel(p) + "."
	if p.Reason != "" {
		text += "\n" + plainPromptReason(p.Reason)
	}
	if p.Resource != "" && p.Action != "tool:exposed_turn" && p.Action != "tool:exec" {
		text += "\nFor: " + p.Resource
	}
	return text
}

func plainPromptReason(reason string) string {
	switch reason {
	case "this turn read untrusted content":
		return "It read outside content first, so it’s checking with you."
	case "this turn holds private data and read untrusted content":
		return "It has private information and read outside content, so it’s checking with you."
	case "budget exceeded on tool_calls":
		return "It reached its tool call limit, so it’s checking before continuing."
	case "budget exceeded on spend":
		return "It reached its spending limit, so it’s checking before continuing."
	case "budget exceeded on egress_bytes":
		return "It reached its data transfer limit, so it’s checking before continuing."
	}
	if source, ok := strings.CutPrefix(reason, "this turn read untrusted content from "); ok {
		if source == "fetch_url" {
			return "It read a web page first (fetch_url), so it’s checking with you."
		}
		return "It read outside content first (" + source + "), so it’s checking with you."
	}
	return reason
}

func promptDecisionAnswer(p *Prompt, decision PromptDecision) string {
	verb := "Denied"
	if decision == PromptApproved {
		verb = "Approved"
	}
	return verb + ": " + promptActionLabel(p) + "."
}

func withdrawnPromptText(p *Prompt) string {
	if p != nil {
		switch p.Decision {
		case PromptApproved:
			return "Approved"
		case PromptDenied:
			return "Denied"
		case PromptTimedOut:
			return "Expired"
		}
		if !p.ExpiresAt.IsZero() && !time.Now().Before(p.ExpiresAt) {
			return "Expired"
		}
	}
	return "This approval is no longer waiting. If it expired or the work stopped, open the conversation and send your request again."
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
