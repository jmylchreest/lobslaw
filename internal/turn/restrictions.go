package turn

import (
	"context"
	"slices"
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

// InboxRestrictions also covers legacy items whose promptguard finding was never persisted.
func InboxRestrictions(item *pb.BotInboxItem) *pb.WorkRestrictions {
	if item == nil {
		return nil
	}
	flagged := len(promptguard.Scan(item.Subject+"\n\n"+item.Body)) > 0
	return CombineRestrictions(item.WorkRestrictions, &pb.WorkRestrictions{Flagged: flagged})
}
