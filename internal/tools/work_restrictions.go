package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/turn"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// Edge settings are trusted operator data; model arguments cannot supply or replace a ceiling.
func messageRestrictions(ctx context.Context, bots compute.BotResolver, sender, recipient, requested string) (*lobslawv1.WorkRestrictions, error) {
	asked, err := requestedCeiling(sender, recipient, requested)
	if err != nil {
		return nil, err
	}
	edge := compute.TrustedHandoffCeiling(ctx, sender, recipient)
	if edge == nil {
		profile, err := bots.ResolveBot(ctx, sender)
		if err != nil {
			return nil, fmt.Errorf("resolve sender ceiling: %w", err)
		}
		if ceiling, ok := profile.MessageCeilings[recipient]; ok {
			edge = &lobslawv1.ToolCeiling{Allow: append([]string(nil), ceiling.GetAllow()...), Sender: sender, Recipient: recipient}
		}
	}
	restrictions := turn.RestrictionsFrom(ctx)
	if edge != nil {
		restrictions = turn.CombineRestrictions(restrictions, &lobslawv1.WorkRestrictions{Ceilings: []*lobslawv1.ToolCeiling{edge}})
	}
	// The sender may narrow a handoff, never widen it: requested tools are one more ceiling to intersect.
	if asked != nil {
		restrictions = turn.CombineRestrictions(restrictions, &lobslawv1.WorkRestrictions{Ceilings: []*lobslawv1.ToolCeiling{asked}})
	}
	return restrictions, nil
}

// requestedCeiling turns a handoff's tools argument into one more ceiling; empty means no change.
func requestedCeiling(sender, recipient, raw string) (*lobslawv1.ToolCeiling, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	allow := make([]string, 0)
	seen := make(map[string]struct{})
	for _, entry := range strings.Split(raw, ",") {
		if entry = strings.TrimSpace(entry); entry != "" {
			if _, duplicate := seen[entry]; !duplicate {
				seen[entry] = struct{}{}
				allow = append(allow, entry)
			}
		}
	}
	if len(allow) == 0 {
		return nil, errors.New("tools: name at least one tool, or leave it out")
	}
	if len(allow) > turn.MaxCeilingEntries {
		return nil, fmt.Errorf("tools: at most %d tools", turn.MaxCeilingEntries)
	}
	for _, entry := range allow {
		if len(entry) > turn.MaxCeilingEntryBytes {
			return nil, errors.New("tools: a tool name is too long")
		}
	}
	// Never a trusted handoff: the sender is asking, not authorising.
	return &lobslawv1.ToolCeiling{Allow: allow, Sender: sender, Recipient: recipient}, nil
}
