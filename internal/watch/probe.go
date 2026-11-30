package watch

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/jmylchreest/lobslaw/internal/turn"
)

// ErrNotProbing is watch_report called anywhere but the watch check's own turn.
var ErrNotProbing = errors.New(ReportTool + " only works in the turn of a scheduled watch check")

type reportsKey struct{}

// Reports collects one probe turn's watch_report calls; tool calls may run concurrently.
type Reports struct {
	turnID string
	mu     sync.Mutex
	last   *Report
}

// WithReports marks ctx as the probe turn turnID; nested turns inherit the mark but cannot report.
func WithReports(ctx context.Context, turnID string) (context.Context, *Reports) {
	r := &Reports{turnID: turnID}
	return context.WithValue(ctx, reportsKey{}, r), r
}

// Probing reports whether ctx is inside a watch check, including any turn it started.
func Probing(ctx context.Context) bool {
	_, ok := ctx.Value(reportsKey{}).(*Reports)
	return ok
}

// Record keeps a report, but only from the probe turn itself: a delegated turn must not decide what the watch saw.
func Record(ctx context.Context, r Report) error {
	reports, ok := ctx.Value(reportsKey{}).(*Reports)
	if !ok {
		return ErrNotProbing
	}
	if id, _ := turn.IdentityFrom(ctx); id.TurnID != reports.turnID {
		return ErrNotProbing
	}
	reports.mu.Lock()
	defer reports.mu.Unlock()
	reports.last = &r
	return nil
}

// Result is what the probe turn produced: its last report if it made one, otherwise why not.
func (r *Reports) Result(loopErr error, approvalNeeded string) (Report, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.last != nil:
		return *r.last, nil
	case loopErr != nil:
		return Report{}, fmt.Errorf("agent loop: %w", loopErr)
	case approvalNeeded != "":
		return Report{}, fmt.Errorf("a step needed approval nobody was there to give: %s", approvalNeeded)
	default:
		return Report{}, ErrNoReport
	}
}
