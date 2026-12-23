package turn

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/promptguard"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type restrictionsKey struct{}
type restrictionsState struct {
	value atomic.Pointer[pb.WorkRestrictions]
}

// CombineRestrictions preserves alternatives within each ceiling and intersects across ceilings.
func CombineRestrictions(values ...*pb.WorkRestrictions) *pb.WorkRestrictions {
	out := &pb.WorkRestrictions{}
	for _, value := range values {
		if value == nil {
			continue
		}
		out.Flagged = out.Flagged || value.Flagged
		if len(value.Ceilings) > MaxWorkCeilings {
			return &pb.WorkRestrictions{Flagged: out.Flagged, Ceilings: []*pb.ToolCeiling{{}}}
		}
		for _, ceiling := range value.Ceilings {
			if slices.ContainsFunc(out.Ceilings, func(c *pb.ToolCeiling) bool { return proto.Equal(c, ceiling) }) {
				continue
			}
			if ceiling == nil || len(out.Ceilings) >= MaxWorkCeilings || len(ceiling.Allow) > MaxCeilingEntries {
				return &pb.WorkRestrictions{Flagged: out.Flagged || value.Flagged, Ceilings: []*pb.ToolCeiling{{}}}
			}
			for _, entry := range ceiling.Allow {
				if len(entry) > MaxCeilingEntryBytes {
					return &pb.WorkRestrictions{Flagged: out.Flagged, Ceilings: []*pb.ToolCeiling{{}}}
				}
			}
			out.Ceilings = append(out.Ceilings, proto.Clone(ceiling).(*pb.ToolCeiling))
		}
	}
	if len(out.Ceilings) == 0 && !out.Flagged {
		return nil
	}
	return out
}

// WithRestrictions starts a runner accumulator without relaxing inherited work.
func WithRestrictions(ctx context.Context, value *pb.WorkRestrictions) context.Context {
	state := &restrictionsState{}
	state.value.Store(CombineRestrictions(RestrictionsFrom(ctx), value))
	return context.WithValue(ctx, restrictionsKey{}, state)
}

// RestrictionsFrom returns a copy so handlers cannot mutate the runner's authority.
func RestrictionsFrom(ctx context.Context) *pb.WorkRestrictions {
	if state, ok := ctx.Value(restrictionsKey{}).(*restrictionsState); ok {
		return CombineRestrictions(state.value.Load())
	}
	return nil
}

// IncludeRestrictions only tightens authority when a turn consumes additional delegated work.
func IncludeRestrictions(ctx context.Context, value *pb.WorkRestrictions) {
	if state, ok := ctx.Value(restrictionsKey{}).(*restrictionsState); ok {
		for {
			old := state.value.Load()
			if state.value.CompareAndSwap(old, CombineRestrictions(old, value)) {
				return
			}
		}
	}
}

// CeilingRefusal identifies the first denying edge without granting absent recipient tools.
func CeilingRefusal(ctx context.Context, name string, risk types.RiskTier) string {
	for _, ceiling := range RestrictionsFrom(ctx).GetCeilings() {
		matched := false
		for _, entry := range ceiling.Allow {
			if entry == name || (risk.IsValid() && entry == string(risk)) {
				matched = true
				break
			}
		}
		if !matched {
			if ceiling.Sender != "" && ceiling.Recipient != "" {
				return ceiling.Sender + " → " + ceiling.Recipient
			}
			return "inherited from delegated work"
		}
	}
	return ""
}

// InboxPromptguardDetectors uses the scheduler's pre-wrap scan when present.
// Ordinary and legacy items still have their full subject and body scanned.
func InboxPromptguardDetectors(item *pb.BotInboxItem) []string {
	// Only the scheduler records a pre-wrap scan; any other sender is rescanned in full.
	if scan := item.GetPromptguardScan(); scan != nil && strings.HasPrefix(item.GetSender(), "schedule:") {
		return scan.GetDetectors()
	}
	return promptguard.DetectorNames(promptguard.Scan(item.GetSubject() + "\n\n" + item.GetBody()))
}

// InboxRestrictions combines local promptguard findings with inherited restrictions.
func InboxRestrictions(item *pb.BotInboxItem) *pb.WorkRestrictions {
	if item == nil {
		return nil
	}
	flagged := len(InboxPromptguardDetectors(item)) > 0
	return CombineRestrictions(item.WorkRestrictions, &pb.WorkRestrictions{Flagged: flagged})
}

// ReaderRestrictions is InboxRestrictions, less the reader's own edge on the answer to its own post.
func ReaderRestrictions(item *pb.BotInboxItem, reader string) *pb.WorkRestrictions {
	value := InboxRestrictions(item)
	if value == nil || reader == "" || len(value.Ceilings) == 0 {
		return value
	}
	// DECISION: only an FSM-minted answer sheds the edge; anything else bounced back keeps it.
	if item.GetKind() != pb.InboxKind_INBOX_KIND_ANSWER || item.GetCorrelationId() == "" || item.GetId() != item.GetCorrelationId()+"-result" {
		return value
	}
	kept := make([]*pb.ToolCeiling, 0, len(value.Ceilings))
	for _, ceiling := range value.Ceilings {
		if ceiling.GetSender() == reader && "bot:"+ceiling.GetRecipient() == item.GetSender() {
			continue
		}
		kept = append(kept, ceiling)
	}
	if len(kept) == len(value.Ceilings) {
		return value
	}
	value.Ceilings = kept
	if len(kept) == 0 && !value.Flagged {
		return nil
	}
	return value
}

// WithoutOwnEdges drops ceilings the bot itself set on its outgoing edges.
func WithoutOwnEdges(value *pb.WorkRestrictions, bot string) *pb.WorkRestrictions {
	if value == nil || bot == "" || len(value.Ceilings) == 0 {
		return value
	}
	kept := make([]*pb.ToolCeiling, 0, len(value.Ceilings))
	for _, ceiling := range value.Ceilings {
		if ceiling.GetSender() == bot {
			continue
		}
		kept = append(kept, ceiling)
	}
	value.Ceilings = kept
	if len(kept) == 0 && !value.Flagged {
		return nil
	}
	return value
}
