package gateway

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"strconv"
	"time"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

// reviewInlineBytes keeps a review within one Telegram message; longer ones go as a file.
const reviewInlineBytes = 3000

var errReviewNotYours = errors.New("this review was not addressed to you")

// reviewerClaims admits a review tap only from a private chat whose sender may still run command.
func (h *TelegramHandler) reviewerClaims(ctx context.Context, q *tgCallbackQuery, command, what string) (*types.Claims, bool) {
	if isSharedChat(q.Message.Chat) || q.Message.Chat.ID != q.From.ID {
		h.answerCallback(q, "Review "+what+" in a private chat with the bot.")
		return nil, false
	}
	scope, ok := h.resolveScope(q.From)
	if !ok {
		h.answerCallback(q, "You are not authorised to review "+what+".")
		return nil, false
	}
	claims := &types.Claims{UserID: h.principalFor(ctx, q.From), Scope: scope}
	claims.Roles = h.rolesFor(claims.UserID)
	if h.cfg.CommandAuthorizer == nil || !h.cfg.CommandAuthorizer.AllowsCommand(ctx, claims, command) {
		h.answerCallback(q, "You are not authorised to review "+what+".")
		return nil, false
	}
	return claims, true
}

// pendingReview returns the open review prompt raised for userID in this chat.
func (h *TelegramHandler) pendingReview(id string, chatID int64, userID string) (*Prompt, error) {
	p, err := h.cfg.Prompts.Get(id)
	if err != nil {
		return nil, err
	}
	if p.Channel != "telegram" || p.ChannelID != strconv.FormatInt(chatID, 10) || p.RaisedFor == "" || p.RaisedFor == types.AnonymousUserID || p.RaisedFor != userID {
		return nil, errReviewNotYours
	}
	if p.Decision != PromptPending {
		return nil, ErrPromptResolved
	}
	if !time.Now().Before(p.ExpiresAt) {
		return nil, ErrPromptExpired
	}
	return p, nil
}

// sendReviewText delivers the whole text before any decision buttons are offered.
func (h *TelegramHandler) sendReviewText(ctx context.Context, chatID int64, text, caption, filename string) error {
	_, err := h.sendReviewTextMessage(ctx, chatID, text, caption, filename)
	return err
}

func (h *TelegramHandler) sendReviewTextMessage(ctx context.Context, chatID int64, text, caption, filename string) (int64, error) {
	if len(text) <= reviewInlineBytes {
		return h.sendTaskButtons(ctx, chatID, text)
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("chat_id", strconv.FormatInt(chatID, 10)); err != nil {
		return 0, err
	}
	if err := writer.WriteField("caption", caption); err != nil {
		return 0, err
	}
	part, err := writer.CreateFormFile("document", filename)
	if err != nil {
		return 0, err
	}
	if _, err := io.WriteString(part, text); err != nil {
		return 0, err
	}
	if err := writer.Close(); err != nil {
		return 0, err
	}
	return h.botRequestMessage(ctx, "sendDocument", writer.FormDataContentType(), &body)
}
