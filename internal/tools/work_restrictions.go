package tools

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/turn"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// Edge settings are trusted operator data; model arguments cannot supply or replace a ceiling.
func messageRestrictions(ctx context.Context, bots compute.BotResolver, sender, recipient string, args map[string]string) (*lobslawv1.WorkRestrictions, error) {
	asked, err := requestedCeiling(sender, recipient, args)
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

// requestedCeiling turns a handoff's tools argument into one more ceiling; an omitted argument means no change.
func requestedCeiling(sender, recipient string, args map[string]string) (*lobslawv1.ToolCeiling, error) {
	raw, ok := args["tools"]
	if !ok {
		return nil, nil
	}
	var allow []string
	for entry := range strings.SplitSeq(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" || slices.Contains(allow, entry) {
			continue
		}
		if len(entry) > turn.MaxCeilingEntryBytes {
			return nil, errors.New("tools: a tool name is too long")
		}
		if len(allow) == turn.MaxCeilingEntries {
			return nil, fmt.Errorf("tools: at most %d tools", turn.MaxCeilingEntries)
		}
		allow = append(allow, entry)
	}
	if len(allow) == 0 {
		return nil, errors.New("tools: name at least one tool, or leave it out")
	}
	// Never a trusted handoff: the sender is asking, not authorising.
	return &lobslawv1.ToolCeiling{Allow: allow, Sender: sender, Recipient: recipient}, nil
}

// restrictionsStore reports whether queued work keeps its ceilings once stored.
type restrictionsStore interface{ WorkRestrictionsActive() bool }

// queuedToolsKept refuses a narrowed handoff the store would save without its ceiling, or cannot say.
func queuedToolsKept(svc InboxService, args map[string]string) error {
	if _, ok := args["tools"]; !ok {
		return nil
	}
	if store, ok := svc.(restrictionsStore); !ok || !store.WorkRestrictionsActive() {
		return errors.New("tools: needs active data contract 10 so queued work keeps it; leave it out until the upgrade completes")
	}
	return nil
}
