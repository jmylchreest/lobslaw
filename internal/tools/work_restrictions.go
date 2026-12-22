package tools

import (
	"context"
	"fmt"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/turn"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// Edge settings are trusted operator data; model arguments cannot supply or replace a ceiling.
func messageRestrictions(ctx context.Context, bots compute.BotResolver, sender, recipient string) (*lobslawv1.WorkRestrictions, error) {
	edge := compute.TrustedHandoffCeiling(ctx, sender, recipient)
	if edge == nil {
		profile, err := bots.ResolveBot(ctx, sender)
		if err != nil {
			return nil, fmt.Errorf("resolve sender ceiling: %w", err)
		}
		ceiling, ok := profile.MessageCeilings[recipient]
		if !ok {
			return turn.RestrictionsFrom(ctx), nil
		}
		edge = &lobslawv1.ToolCeiling{Allow: append([]string(nil), ceiling.GetAllow()...), Sender: sender, Recipient: recipient}
	}
	return turn.CombineRestrictions(turn.RestrictionsFrom(ctx), &lobslawv1.WorkRestrictions{Ceilings: []*lobslawv1.ToolCeiling{edge}}), nil
}
