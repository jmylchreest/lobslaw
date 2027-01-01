package node

import (
	"context"
	"fmt"
	"strings"
	"time"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func (n *Node) reportScheduledApproval(ctx context.Context, c *pb.AgentCommitment, kind string, at time.Time, localOnly bool) {
	name := "Your"
	botID, _ := strings.CutPrefix(c.Owner, "bot:")
	if c.Params["channel"] == "bot" {
		botID = c.Params["chat_id"]
	}
	if n.botSvc != nil && botID != "" && botID != c.Owner {
		bot, err := n.botSvc.Get(ctx, botID)
		if err == nil && bot.DisplayName != "" {
			name = bot.DisplayName + "'s"
		}
	}
	loc, err := time.LoadLocation(n.resolveUserTimezone(c.CreatedFor))
	if err != nil {
		loc = time.UTC
	}
	text := fmt.Sprintf("%s %s %s didn't run: it needed your approval, and scheduled work can't ask yet.", name, at.In(loc).Format("15:04"), kind)
	if n.hearth != nil && c.Params["channel"] == "bot" {
		if err := n.deliverHearthReminder(ctx, c, text, localOnly, false); err != nil {
			n.log.Error("scheduler: approval note could not reach Hob conversation", "id", c.Id, "err", err)
		}
	}
	if err := n.notifyCommitment(ctx, c, c.Params["channel"], c.Params["chat_id"], "scheduled work needed approval", text); err != nil {
		n.log.Warn("scheduler: approval note could not reach notification channels", "id", c.Id, "err", err)
	}
}
