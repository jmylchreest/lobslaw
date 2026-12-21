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
	ConfirmationLabels    []commandrisk.RiskLabel
	ConfirmationReason    string
}

// ContextUsage describes the provider request that produced the visible reply.
type ContextUsage struct {
	PromptTokens       int
	WindowTokens       int
	ReserveTokens      int
	Approximate        bool
	ToolOutputWithheld bool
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
