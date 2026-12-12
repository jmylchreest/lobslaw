package gateway

import (
	"context"
	"strconv"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func privateTelegramUser(chat tgChat, from *tgUser) bool {
	return chat.Type == "private" && chat.ID > 0 && from != nil && from.ID == chat.ID
}

func telegramQuestionKey(chat, message int64) string {
	return chatTurnKey(strconv.FormatInt(chat, 10), strconv.FormatInt(message, 10))
}

func (h *TelegramHandler) askTelegram(ctx context.Context, msg *tgMessage, req turn.Request, resp *turn.Response) {
	chat := msg.Chat.ID
	q, err := checkpoint(req, resp, "", strconv.FormatInt(msg.From.ID, 10))
	if err != nil || h.questions == nil {
		h.sendText(chat, questionFailed)
		return
	}
	// Reserve a message ID before publishing buttons. Even a fast tap or
	// text reply is now bound to a durable, already visible checkpoint.
	id, err := h.telegramMessageID(ctx, "sendMessage", map[string]any{"chat_id": chat, "text": "Preparing a question…"})
	if err != nil {
		h.sendText(chat, questionFailed)
		return
	}
	key := telegramQuestionKey(chat, id)
	if err = h.questions.save(key, q); err != nil {
		h.sendText(chat, questionFailed)
		return
	}
	rows := make([][]map[string]string, 0, len(q.Choices)+1)
	for i, choice := range q.Choices {
		rows = append(rows, []map[string]string{{"text": choice, "callback_data": q.action(strconv.Itoa(i))}})
	}
	rows = append(rows, []map[string]string{{"text": "Stop", "callback_data": q.action("stop")}})
	body := map[string]any{
		"chat_id": chat, "message_id": id,
		"text":                 q.prompt(resp.Question, "Use a button or reply directly to this message."),
		"link_preview_options": map[string]bool{"is_disabled": true},
		"reply_markup":         map[string]any{"inline_keyboard": rows},
	}
	if _, err = h.telegramMessageID(ctx, "editMessageText", body); err != nil {
		_, _ = h.questions.consume(key, q.ID)
		h.sendText(chat, questionFailed)
	}
}

func (h *TelegramHandler) telegramAnswer(ctx context.Context, msg *tgMessage, edit bool) bool {
	if h.questions == nil || msg.ReplyToMessage == nil || !privateTelegramUser(msg.Chat, msg.From) {
		return false
	}
	text := msg.Text
	if edit || messageHasMedia(msg) {
		text = ""
	}
	return h.handleTelegramAnswer(ctx, msg.Chat, msg.From, msg.ReplyToMessage.MessageID, "", text)
}

func (h *TelegramHandler) handleTelegramAnswer(ctx context.Context, chat tgChat, from *tgUser, id int64, action, text string) bool {
	handler := questionHandler{
		store: h.questions, gate: h.gate, slots: h.turns, router: h.cfg.TeamRouter, caps: h.cfg.DefaultBudget,
		claims: func(ctx context.Context) *types.Claims {
			scope, ok := h.resolveScope(from)
			if !ok {
				return nil
			}
			user := h.principalFor(ctx, from)
			return &types.Claims{UserID: user, Scope: scope, Roles: h.rolesFor(user)}
		},
		closeCard: func(q *channelQuestion, stopped bool) {
			_, _ = h.telegramMessageID(ctx, "editMessageText", map[string]any{"chat_id": chat.ID, "message_id": id, "text": q.receipt(stopped), "reply_markup": map[string]any{"inline_keyboard": [][]any{}}, "link_preview_options": map[string]bool{"is_disabled": true}})
		},
		notify: func(s string) { h.sendText(chat.ID, s) },
		resume: func(ctx context.Context, c *Continuation, q *channelQuestion, answer string) {
			turnCtx, done := h.startResponsivenessGuards(ctx, chat.ID)
			defer done()
			resp, err := h.questions.resume(turnCtx, c, q, answer, h.conv)
			if err != nil {
				h.sendText(chat.ID, classifyAgentError(err))
				return
			}
			h.notifyPolicyDenials(chat.ID, resp.ToolCalls)
			switch {
			case resp.NeedsConfirmation && h.cfg.Prompts != nil:
				h.sendConfirmationKeyboard(chat.ID, c.Request, resp, q.Session)
			case resp.NeedsConfirmation:
				h.sendText(chat.ID, "Confirmation required: "+resp.ConfirmationReason)
			case resp.Reply == "":
				h.sendText(chat.ID, "(empty reply)")
			default:
				h.sendText(chat.ID, resp.Reply)
			}
			h.SendAttachments(ctx, chat.ID, resp.Attachments, h.cfg.ArtifactOpener)
		},
	}
	return handler.handle(ctx, channelReply{key: telegramQuestionKey(chat.ID, id), sender: strconv.FormatInt(from.ID, 10), action: action, text: text})
}

func (h *TelegramHandler) canAskTelegram(msg *tgMessage, edit bool, notice *telegramNoticeRef) bool {
	return h.questions != nil && !edit && notice == nil && privateTelegramUser(msg.Chat, msg.From)
}

func (h *TelegramHandler) telegramQuestionTap(ctx context.Context, q *tgCallbackQuery) {
	if q.Message != nil && privateTelegramUser(q.Message.Chat, q.From) {
		h.handleTelegramAnswer(ctx, q.Message.Chat, q.From, q.Message.MessageID, q.Data, "")
	}
}
