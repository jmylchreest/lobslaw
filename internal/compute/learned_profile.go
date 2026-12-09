package compute

import (
	"context"
	"slices"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/internal/watch"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type learnedProfileKey struct{}

func (a *Agent) learnedProfileFor(ctx context.Context, req ProcessMessageRequest) string {
	if a.cfg.LearnedProfile == nil || req.Bot != nil || req.BotID != "" || req.SharedConversation ||
		req.ChannelID == "" || TaskIDFrom(ctx) != "" || watch.Probing(ctx) || req.IsReviewFork {
		return ""
	}
	switch req.Channel {
	case "telegram", "slack", "rest":
	default:
		return ""
	}
	id, ok := turn.IdentityFrom(ctx)
	if !ok || id.Shared || id.UserID == "" || id.UserID == types.AnonymousUserID || id.Principal.IsZero() ||
		id.Principal != a.cfg.Identity.Resolve(id.UserID) || id.Principal != identity.User(id.Principal.ID()) {
		return ""
	}
	entries := a.cfg.LearnedProfile(ctx, req.Channel, req.ChannelID, id.UserID)
	if len(entries) == 0 {
		return ""
	}
	return "# Learned preferences for this private conversation\n\n" +
		"These are background preferences. The user's current request takes precedence.\n\n- " +
		strings.Join(entries, "\n- ")
}

// The learned block exists only on the provider request. Paused turns keep
// their original prompt but resolve this block again when they resume.
func addLearnedProfile(messages []Message, block string) []Message {
	if block == "" {
		return messages
	}
	if len(messages) > 0 && messages[0].Role == "system" {
		out := slices.Clone(messages)
		out[0].Content += "\n\n" + block
		return out
	}
	return append([]Message{{Role: "system", Content: block}}, messages...)
}
