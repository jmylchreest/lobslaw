package compute

import (
	"context"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
)

// confinementSlot carries a builtin's sandbox report back to runBuiltin;
// BuiltinFunc's return shape has no room for it.
type confinementSlot struct{ report *sandbox.EnforcementReport }

type confinementSlotKey struct{}

func withConfinementSlot(ctx context.Context) (context.Context, *confinementSlot) {
	slot := &confinementSlot{}
	return context.WithValue(ctx, confinementSlotKey{}, slot), slot
}

// RecordConfinement lets a builtin that spawns a sandboxed subprocess
// hand its report to the executor. A no-op outside a builtin call.
func RecordConfinement(ctx context.Context, rep sandbox.EnforcementReport) {
	if slot, ok := ctx.Value(confinementSlotKey{}).(*confinementSlot); ok {
		slot.report = &rep
	}
}
