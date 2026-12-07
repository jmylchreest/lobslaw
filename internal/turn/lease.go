package turn

import (
	"context"
	"errors"
)

// ErrLeaseLost identifies work interrupted by losing cluster conversation ownership.
var ErrLeaseLost = errors.New("gateway: cluster turn lease lost")

type leaseLossKey struct{}

// WithLeaseLoss preserves ownership loss even when caller cancellation wins the context cause.
func WithLeaseLoss(ctx context.Context, lost <-chan struct{}) context.Context {
	return context.WithValue(ctx, leaseLossKey{}, lost)
}

// LeaseLost also checks the independent signal because context keeps its first cancellation cause.
func LeaseLost(ctx context.Context) bool {
	lost, _ := ctx.Value(leaseLossKey{}).(<-chan struct{})
	select {
	case <-lost:
		return true
	default:
		return errors.Is(context.Cause(ctx), ErrLeaseLost)
	}
}
