package compute

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/identity"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// BotProfile is everything a turn needs to know about which bot it is.
//
// Resolved once at the start of a turn and never re-read, so a bot
// re-instructed mid-turn finishes under the brief it started with.
type BotProfile struct {
	NotifyOwnerWhenExposed bool
	MessageCeilings        map[string]*pb.ToolCeiling
	ExposedActions         types.ExposedActions
	ID                     string
	DisplayName            string
	Instructions           string
	// Owner is the human principal this bot serves — "user:alice".
	Owner         string
	IsCoordinator bool
	// Tools is the registry filter. Empty means the node's full set.
	// GitHub writes additionally require an explicitly named tool.
	Tools []string
	// Denied is subtracted after Tools, whatever Tools says.
	// Empty allowlist means everything; Denied still removes ask_bot
	// from a child so stripping one name cannot re-grant it.
	Denied     []string
	MayMessage []string
	ModelRole  string
	Caps       BudgetCaps
}

// Principal is the identity this bot's turns run as.
func (p *BotProfile) Principal() identity.Principal {
	if p == nil {
		return ""
	}
	return identity.Bot(p.ID)
}

func (p *BotProfile) IsSpecialist() bool { return p != nil && !p.IsCoordinator }

// Specialists work from the supplied task transcript, not a saved diary.
// Enforced by FilterTools at both advertisement and dispatch boundaries.
func specialistMemoryTool(name string) bool {
	return strings.HasPrefix(name, "memory_") || strings.HasPrefix(name, "pinned_") ||
		strings.HasPrefix(name, "dream_") || strings.HasPrefix(name, "session_")
}

// MayMessageBot reports whether this bot has a declared edge to another.
func (p *BotProfile) MayMessageBot(target string) bool {
	if p == nil {
		return false
	}
	return slices.Contains(p.MayMessage, strings.TrimSpace(target))
}

// FilterTools narrows a tool list to what this bot may be shown.
//
// An empty allowlist means the node's full set, NOT the empty set.
// GitHub writes are withheld until explicitly included in the allowlist.
// Denied is subtracted last and unconditionally.
func (p *BotProfile) FilterTools(all []Tool) []Tool {
	if p == nil {
		return all
	}
	out := all
	if len(p.Tools) > 0 {
		allowed := make(map[string]struct{}, len(p.Tools))
		for _, name := range p.Tools {
			allowed[strings.TrimSpace(name)] = struct{}{}
		}
		kept := make([]Tool, 0, len(all))
		for _, t := range all {
			if _, ok := allowed[t.Name]; ok {
				kept = append(kept, t)
			}
		}
		out = kept
	}
	if len(p.Denied) == 0 && !p.IsSpecialist() && len(p.Tools) > 0 {
		return out
	}
	kept := make([]Tool, 0, len(out))
	for _, t := range out {
		// Connector write roles must be explicitly granted, including for a coordinator.
		if GitHubWriteTool(t.Name) && len(p.Tools) == 0 {
			continue
		}
		if !slices.Contains(p.Denied, t.Name) && !(p.IsSpecialist() && specialistMemoryTool(t.Name)) {
			kept = append(kept, t)
		}
	}
	return kept
}

// Without returns a copy that will never be shown the named tools.
func (p *BotProfile) Without(names ...string) *BotProfile {
	if p == nil {
		return nil
	}
	clone := *p
	clone.Denied = append(append([]string(nil), p.Denied...), names...)
	return &clone
}

// BotResolver answers "which bot is this".
type BotResolver interface {
	ResolveBot(ctx context.Context, botID string) (*BotProfile, error)
}

// ErrBotDisabled is returned for a bot that exists but is switched off.
var ErrBotDisabled = errors.New("bot is disabled")

type exposedActionsKey struct{}
type notifyOwnerWhenExposedKey struct{}

// Each turn replaces inherited settings so a parent's choice cannot weaken a child bot.
func withExposedActions(ctx context.Context, bot *BotProfile) context.Context {
	mode := types.ExposedActionsApprove
	if bot != nil {
		switch bot.ExposedActions {
		case types.ExposedActionsDeny, types.ExposedActionsOff:
			mode = bot.ExposedActions
		}
	}
	ctx = context.WithValue(ctx, exposedActionsKey{}, mode)
	botID := ""
	if bot != nil && bot.NotifyOwnerWhenExposed {
		botID = bot.ID
	}
	return context.WithValue(ctx, notifyOwnerWhenExposedKey{}, botID)
}
