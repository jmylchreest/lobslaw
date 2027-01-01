package turn

import (
	"context"

	"github.com/jmylchreest/lobslaw/internal/commandrisk"
	"github.com/jmylchreest/lobslaw/internal/identity"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// Request is the channel-facing description of one turn. Channels
// never hold a live budget object — Caps and Spent are enough for a
// local or remote runner to reconstruct one.
type Request struct {
	WorkRestrictions    *pb.WorkRestrictions   `json:"-"`
	UntrustedExposure   bool                   `json:"-"`
	ConnectorProvenance pb.ConnectorProvenance `json:"-"`
	Message             string
	Claims              *types.Claims
	Principal           identity.Principal
	TurnID              string
	Channel             string
	ChannelID           string
	SharedConversation  bool
	Hint                string
	UserTimezone        string
	SystemPrompt        string
	Model               string
	ConversationHistory []Message
	ConversationSummary string
	RecalledContext     string
	Attachments         []types.Attachment
	Caps                BudgetCaps
	Spent               BudgetState
	BotID               string
	Stream              StreamObserver
	SkipEpisodicIngest  bool
	// CheckpointResume: this request continues a saved checkpoint, not an approved confirmation.
	CheckpointResume bool
	// RoutingFloor is the minimum trust tier this turn must run on; set on resume, never invented.
	RoutingFloor types.TrustTier
}

// Response is the per-turn output a channel renders.
type Response struct {
	WorkRestrictions      *pb.WorkRestrictions   `json:"-"`
	UntrustedExposure     bool                   `json:"-"`
	ConnectorProvenance   pb.ConnectorProvenance `json:"-"`
	Reply                 string
	ContextUsage          *ContextUsage `json:"-"`
	ToolCalls             []ToolInvocation
	Attachments           []types.Attachment
	Messages              []Message
	TurnStartIndex        int
	BudgetState           BudgetState
	NeedsConfirmation     bool
	ConfirmationAction    string
	ConfirmationResource  string
	ConfirmationGrantable bool
	// ConfirmationAlwaysWithheld: a remembered "always" grant would not stop this prompt.
	ConfirmationAlwaysWithheld bool
	ConfirmationLabels         []commandrisk.RiskLabel
	ConfirmationPreview        *pb.ApprovalPreview
	ConfirmationReason         string
	// RoutingFloor is the execution floor after this turn; a resume stays at or above it.
	RoutingFloor types.TrustTier
}

// ContextUsage describes a provider request or a request refused during context fitting.
type ContextUsage struct {
	PromptTokens       int
	WindowTokens       int
	ReserveTokens      int
	Overflow           *ContextBreakdown
	Approximate        bool
	ToolOutputWithheld bool
}

// ContextBreakdown partitions the estimated prompt tokens in a refused request.
type ContextBreakdown struct {
	SystemPrompt    int
	ToolDefinitions int
	RecalledContext int
	Summary         int
	ReplayedHistory int
	LiveEvidence    int
}

func (u *ContextUsage) Proto() *pb.ConsoleContextUsage {
	if u == nil {
		return nil
	}
	out := &pb.ConsoleContextUsage{
		PromptTokens: uint64(u.PromptTokens), WindowTokens: uint64(u.WindowTokens), ReserveTokens: uint64(u.ReserveTokens),
		Approximate: u.Approximate, ToolOutputWithheld: u.ToolOutputWithheld,
	}
	if b := u.Overflow; b != nil {
		out.Overflow = &pb.ContextOverflowBreakdown{
			SystemPrompt: uint64(b.SystemPrompt), ToolDefinitions: uint64(b.ToolDefinitions),
			RecalledContext: uint64(b.RecalledContext), Summary: uint64(b.Summary),
			ReplayedHistory: uint64(b.ReplayedHistory), LiveEvidence: uint64(b.LiveEvidence),
		}
	}
	return out
}

func ContextUsageFromProto(p *pb.ConsoleContextUsage) *ContextUsage {
	if p == nil {
		return nil
	}
	out := &ContextUsage{
		PromptTokens: int(p.PromptTokens), WindowTokens: int(p.WindowTokens), ReserveTokens: int(p.ReserveTokens),
		Approximate: p.Approximate, ToolOutputWithheld: p.ToolOutputWithheld,
	}
	if b := p.Overflow; b != nil {
		out.Overflow = &ContextBreakdown{
			SystemPrompt: int(b.SystemPrompt), ToolDefinitions: int(b.ToolDefinitions),
			RecalledContext: int(b.RecalledContext), Summary: int(b.Summary),
			ReplayedHistory: int(b.ReplayedHistory), LiveEvidence: int(b.LiveEvidence),
		}
	}
	return out
}

type contextUsageKey struct{}

func WithContextUsage(ctx context.Context, usage *ContextUsage) context.Context {
	return context.WithValue(ctx, contextUsageKey{}, usage)
}

func ContextUsageFrom(ctx context.Context) *ContextUsage {
	usage, _ := ctx.Value(contextUsageKey{}).(*ContextUsage)
	return usage
}

// StreamObserver receives incremental output when a channel asked
// to stream. Nil on Request means the runner may ignore it.
type StreamObserver interface {
	OnStart(turnID string)
	OnDelta(text string)
	OnDone(*Response)
}
