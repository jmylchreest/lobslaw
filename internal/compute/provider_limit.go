package compute

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"

	"github.com/jmylchreest/lobslaw/internal/turn"
)

var errProviderBusy = errors.New("provider: concurrency slot unavailable")

type limitedChatDriver struct {
	ChatDriver
	slots *providerLimiter
}

func (d *limitedChatDriver) Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	// Queue for as long as the call may run: a lone provider must not fail a turn for being busy.
	if err := d.slots.acquire(ctx); err != nil {
		return nil, Permanent(fmt.Errorf("%w: %w", errProviderBusy, err))
	}
	// Chat consumes the response body before returning, including streamed HTTP bodies.
	defer d.slots.release()
	if err := ctx.Err(); err != nil {
		return nil, Permanent(fmt.Errorf("%w: %w", errProviderBusy, err))
	}
	return d.ChatDriver.Chat(ctx, req)
}

// providerLimiter is a FIFO semaphore: unlike semaphore.Weighted it remembers
// the queue, so a waiting caller can be told how many requests are ahead.
type providerLimiter struct {
	mu       sync.Mutex
	limit    int
	inFlight int
	waiting  []*queueWaiter
}

// queueWaiter is one queued Chat call. notice is nil when the caller's
// context carries no turn.WithQueueNotice; ready closes when a slot is
// handed over, and handed records that under mu before the close.
type queueWaiter struct {
	notice func(ahead int)
	ready  chan struct{}
	handed bool
	// version orders notices made under the limiter's mutex but delivered outside it.
	version   int
	sendMu    sync.Mutex
	delivered int
}

// send delivers a notice unless a later one already arrived, so a slow renumber
// can never show a started call as waiting again.
func (w *queueWaiter) send(version, ahead int) {
	w.sendMu.Lock()
	defer w.sendMu.Unlock()
	if version <= w.delivered {
		return
	}
	w.delivered = version
	w.notice(ahead)
}

func newProviderLimiter(limit int) *providerLimiter {
	return &providerLimiter{limit: limit}
}

// acquire takes one of limit slots, queueing in arrival order while the
// provider is busy. A queued caller is told how many requests are ahead of
// it, then -1 once its own slot arrives.
func (l *providerLimiter) acquire(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	notice := turn.QueueNoticeFrom(ctx)
	l.mu.Lock()
	if l.inFlight < l.limit && len(l.waiting) == 0 {
		l.inFlight++
		l.mu.Unlock()
		return nil
	}
	w := &queueWaiter{notice: notice, ready: make(chan struct{})}
	l.waiting = append(l.waiting, w)
	ahead := l.inFlight + len(l.waiting) - 1
	w.version++
	version := w.version
	l.mu.Unlock()
	if notice != nil {
		w.send(version, ahead)
	}
	select {
	case <-w.ready:
	case <-ctx.Done():
	}
	l.mu.Lock()
	if !w.handed {
		// Cancelled before a slot arrived: leave the line and renumber those behind.
		l.waiting = slices.DeleteFunc(l.waiting, func(other *queueWaiter) bool { return other == w })
		renumber := l.renumberLocked()
		l.mu.Unlock()
		for _, fire := range renumber {
			fire()
		}
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		// Cancelled in the same moment the slot was handed over: give it back.
		renumber := l.handOffLocked()
		l.mu.Unlock()
		for _, fire := range renumber {
			fire()
		}
		return err
	}
	l.mu.Unlock()
	if notice != nil {
		w.send(math.MaxInt, -1)
	}
	return nil
}

// release hands the caller's slot to the first waiter, or frees it.
func (l *providerLimiter) release() {
	l.mu.Lock()
	renumber := l.handOffLocked()
	l.mu.Unlock()
	for _, fire := range renumber {
		fire()
	}
}

// handOffLocked passes a freed slot to the first waiter, or frees it when
// nobody waits. The returned closures carry the renumbered positions of the
// waiters left in line; the caller fires them outside the mutex.
func (l *providerLimiter) handOffLocked() []func() {
	if len(l.waiting) > 0 {
		w := l.waiting[0]
		l.waiting = l.waiting[1:]
		w.handed = true
		close(w.ready)
	} else {
		l.inFlight--
	}
	return l.renumberLocked()
}

// renumberLocked reports the new queue position of every waiter left in line.
func (l *providerLimiter) renumberLocked() []func() {
	notices := make([]func(), 0, len(l.waiting))
	for i, w := range l.waiting {
		if w.notice != nil {
			ahead := l.inFlight + i
			w.version++
			version := w.version
			notices = append(notices, func() { w.send(version, ahead) })
		}
	}
	return notices
}
