package tools

import (
	"github.com/oklog/ulid/v2"

	"github.com/jmylchreest/lobslaw/internal/turn"
)

func stampChatSchedule(params map[string]string, id turn.Identity) {
	if id.Channel != "bot" || id.BotID == "" || id.ChannelID != id.BotID || id.BotOwner.IsZero() || id.UserID == "" || id.Shared {
		return
	}
	// Browser bot chat mints a bare ULID. Scheduled turns and tasks with
	// synthetic turn IDs are not themselves chat messages.
	if _, err := ulid.ParseStrict(id.TurnID); err != nil {
		return
	}
	params[turn.ChatScheduleTurnParam] = id.TurnID
	params["requested_by"] = requesterLabel(id)
}
