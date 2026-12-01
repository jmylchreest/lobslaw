// Package lifecycle contains and bounds concurrent work: a panic ends one
// unit rather than the process, concurrency has a ceiling, and shutdown
// waits for what it started. It imports only the standard library so the
// gateway, scheduler, compute and node packages can all share it.
package lifecycle

import (
	"context"
	"errors"
	"log/slog"
	"runtime/debug"
	"sync"
)

// ErrPanic is what a recovered panic becomes. The value stays in the log
// because it can carry internal state that must not reach a user.
var ErrPanic = errors.New("internal error")

// Recover runs fn and turns a panic into ErrPanic, logging its value and stack.
func Recover(log *slog.Logger, fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			log.Error("recovered from panic", "panic", r, "stack", string(debug.Stack()))
			err = ErrPanic
		}
	}()
	return fn()
}

// Slots caps concurrent work. A full set refuses rather than queues, so
// the caller can say it is busy or leave the work for a later attempt.
type Slots chan struct{}

// NewSlots returns a cap of n.
func NewSlots(n int) Slots { return make(Slots, n) }

// TryAcquire takes a slot without blocking; true obliges a Release.
func (s Slots) TryAcquire() bool {
	select {
	case s <- struct{}{}:
		return true
	default:
		return false
	}
}

// Release returns a slot taken by TryAcquire.
func (s Slots) Release() { <-s }

// Group tracks work that outlives its caller, so shutdown can cancel it
// and wait for it before closing what it writes to.
type Group struct {
	ctx    context.Context
	cancel context.CancelFunc
	log    *slog.Logger

	// mu orders every wg.Go before Stop's Wait, as WaitGroup requires.
	mu      sync.Mutex
	stopped bool
	wg      sync.WaitGroup
}

// NewGroup returns a running group that logs recovered panics to log.
func NewGroup(log *slog.Logger) *Group {
	ctx, cancel := context.WithCancel(context.Background())
	return &Group{ctx: ctx, cancel: cancel, log: log}
}

// Go runs fn with parent's values and deadline, cancelled when the group
// stops. It reports false, without running fn, once Stop has begun.
// A nil group runs fn untracked, still recovering a panic.
func (g *Group) Go(parent context.Context, fn func(context.Context)) bool {
	if g == nil {
		go runDetached(parent, slog.Default(), fn)
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return false
	}
	g.wg.Go(func() {
		ctx, cancel := context.WithCancel(parent)
		defer cancel()
		defer context.AfterFunc(g.ctx, cancel)()
		runDetached(ctx, g.log, fn)
	})
	return true
}

// runDetached runs work with no caller to fail; Recover has logged any panic.
func runDetached(ctx context.Context, log *slog.Logger, fn func(context.Context)) {
	_ = Recover(log, func() error { fn(ctx); return nil })
}

// Stop refuses new work, cancels running work and waits for it to return,
// giving up with ctx's error when ctx ends first. A nil group has nothing to stop.
func (g *Group) Stop(ctx context.Context) error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	g.stopped = true
	g.mu.Unlock()
	g.cancel()

	done := make(chan struct{})
	go func() {
		g.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
