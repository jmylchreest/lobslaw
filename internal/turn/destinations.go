package turn

import "strings"

// InboxPostRecipient resolves the exact bot ID used by inbox_post.
func InboxPostRecipient(botID string) string {
	return strings.TrimSpace(botID)
}

// NotifyRecipient resolves the canonical user ID used by notify.
func (t Identity) NotifyRecipient(userID string) string {
	if userID = strings.TrimSpace(userID); userID != "" {
		return userID
	}
	if !t.BotOwner.IsZero() {
		return strings.TrimPrefix(t.BotOwner.String(), "user:")
	}
	return t.UserID
}
