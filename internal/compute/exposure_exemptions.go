package compute

import (
	"context"
	"slices"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type trustedHandoffKey struct{}
type exposedOwnerNotificationKey struct{}

// ExposedOwnerNotification reports whether this call qualified for owner-only delivery.
func ExposedOwnerNotification(ctx context.Context, userID string) bool {
	target, _ := ctx.Value(exposedOwnerNotificationKey{}).(string)
	return target != "" && target == userID
}

// TrustedHandoffCeiling returns the edge admitted for this inbox post.
func TrustedHandoffCeiling(ctx context.Context, sender, recipient string) *pb.ToolCeiling {
	edge, _ := ctx.Value(trustedHandoffKey{}).(*pb.ToolCeiling)
	if edge.GetSender() == sender && edge.GetRecipient() == recipient {
		return edge
	}
	return nil
}

func (e *Executor) exposureExemption(ctx context.Context, tool *types.ToolDef, params map[string]string) (context.Context, bool) {
	if tool.Path != BuiltinScheme+tool.Name || turn.RestrictionsFrom(ctx).GetFlagged() {
		return ctx, false
	}
	id, _ := turn.IdentityFrom(ctx)
	if !id.IsBot() || id.BotOwner.IsZero() {
		return ctx, false
	}
	var target, reason string
	switch tool.Name {
	case "inbox_post":
		target = turn.InboxPostRecipient(params["bot_id"])
		edge := e.trustedHandoffEdge(ctx, id, target)
		if edge == nil {
			return ctx, false
		}
		// DECISION: bind the checked ceiling to the post so an edge edit cannot widen queued work.
		ctx = context.WithValue(ctx, trustedHandoffKey{}, edge)
		reason = "trusted hand-off edge"
	case "notify":
		optedInBot, _ := ctx.Value(notifyOwnerWhenExposedKey{}).(string)
		target = id.NotifyRecipient(params["user_id"])
		if optedInBot != id.BotID || target == "" || id.BotOwner != identity.User(target) {
			return ctx, false
		}
		ctx = context.WithValue(ctx, exposedOwnerNotificationKey{}, target)
		reason = "notify own owner"
	default:
		return ctx, false
	}
	e.logger.InfoContext(ctx, "policy: exposure confirmation skipped",
		"bot", id.BotID, "tool", tool.Name, "target", target, "reason", reason)
	return ctx, true
}

func (e *Executor) trustedHandoffEdge(ctx context.Context, id turn.Identity, target string) *pb.ToolCeiling {
	if e.cfg.Bots == nil || target == "" || target == id.BotID {
		return nil
	}
	sender, err := e.cfg.Bots.ResolveBot(ctx, id.BotID)
	if err != nil || sender == nil || sender.ID != id.BotID || sender.Owner != id.BotOwner.String() || !sender.MayMessageBot(target) {
		return nil
	}
	ceiling := sender.MessageCeilings[target]
	if !ceiling.GetTrustedHandoff() {
		return nil
	}
	recipient, err := e.cfg.Bots.ResolveBot(ctx, target)
	if err != nil || recipient == nil || recipient.ID != target || recipient.Owner != sender.Owner {
		return nil
	}
	return &pb.ToolCeiling{Allow: slices.Clone(ceiling.GetAllow()), Sender: sender.ID, Recipient: target}
}
