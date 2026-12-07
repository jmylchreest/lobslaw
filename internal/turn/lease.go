package turn

import (
	"context"
	"errors"
	"sync"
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

// WithoutCancelUntilLeaseLoss outlives ctx's deadline but still stops when ownership is lost.
func WithoutCancelUntilLeaseLoss(ctx context.Context) (context.Context, context.CancelFunc) {
	detached, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	lost, _ := ctx.Value(leaseLossKey{}).(<-chan struct{})
	if lost == nil {
		return detached, func() { cancel(nil) }
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-lost:
			cancel(ErrLeaseLost)
		case <-done:
		}
	}()
	return detached, sync.OnceFunc(func() {
		close(done)
		cancel(nil)
	})
}
