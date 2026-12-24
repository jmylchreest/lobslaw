package compute

import (
	"context"
	"errors"
	"fmt"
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

// queueWaiter is one queued Chat call. ready closes when a slot is handed
// over, and handed records that under mu before the close. box is nil when
// the caller's context carries no turn.WithQueueNotice.
type queueWaiter struct {
	ready  chan struct{}
	handed bool
	box    *noticeBox
}

// noticeBox delivers one waiter's positions on its own goroutine, so a slow
// progress sink never holds up a release, a cancellation or another chat.
// Undelivered positions collapse to the latest, and nothing follows the start.
type noticeBox struct {
	notice  func(ahead int)
	wake    chan struct{}
	mu      sync.Mutex
	ahead   int
	pending bool
	closed  bool
}

func newNoticeBox(notice func(ahead int)) *noticeBox {
	b := &noticeBox{notice: notice, wake: make(chan struct{}, 1)}
	go b.run()
	return b
}

// post records the latest position without blocking; -1 (started) is the last.
func (b *noticeBox) post(ahead int) {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.ahead, b.pending, b.closed = ahead, true, ahead < 0
	b.mu.Unlock()
	b.signal()
}

// stop ends delivery for a waiter that left the line, dropping anything undelivered.
func (b *noticeBox) stop() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.pending, b.closed = false, true
	b.mu.Unlock()
	b.signal()
}

func (b *noticeBox) signal() {
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

func (b *noticeBox) run() {
	for range b.wake {
		b.mu.Lock()
		ahead, pending, closed := b.ahead, b.pending, b.closed
		b.pending = false
		b.mu.Unlock()
		if pending {
			b.notice(ahead)
		}
		if closed {
			return
		}
	}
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
	w := &queueWaiter{ready: make(chan struct{})}
	if notice != nil {
		w.box = newNoticeBox(notice)
	}
	l.waiting = append(l.waiting, w)
	w.box.post(l.inFlight + len(l.waiting) - 1)
	l.mu.Unlock()
	select {
	case <-w.ready:
	case <-ctx.Done():
	}
	l.mu.Lock()
	if !w.handed {
		// Cancelled before a slot arrived: leave the line and renumber those behind.
		l.waiting = slices.DeleteFunc(l.waiting, func(other *queueWaiter) bool { return other == w })
		l.renumberLocked()
		l.mu.Unlock()
		w.box.stop()
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		// Cancelled in the same moment the slot was handed over: give it back.
		l.handOffLocked()
		l.mu.Unlock()
		w.box.stop()
		return err
	}
	l.mu.Unlock()
	w.box.post(-1)
	return nil
}

// release hands the caller's slot to the first waiter, or frees it.
func (l *providerLimiter) release() {
	l.mu.Lock()
	l.handOffLocked()
	l.mu.Unlock()
}

// handOffLocked passes a freed slot to the first waiter, or frees it when nobody waits.
func (l *providerLimiter) handOffLocked() {
	if len(l.waiting) > 0 {
		w := l.waiting[0]
		l.waiting = l.waiting[1:]
		w.handed = true
		close(w.ready)
	} else {
		l.inFlight--
	}
	l.renumberLocked()
}

// renumberLocked posts the new queue position of every waiter left in line; posting never blocks.
func (l *providerLimiter) renumberLocked() {
	for i, w := range l.waiting {
		w.box.post(l.inFlight + i)
	}
}
