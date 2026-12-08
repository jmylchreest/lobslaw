package gateway

import (
	"context"
	"log/slog"
	"testing"
	"time"
)

// gatedJudge holds each verdict until the test releases it, so the
// queue can be moved on while a message is being judged. It ignores its
// deadline on purpose: the verdict lands when the test says, however
// long the gate's budget is.
type gatedJudge struct {
	called  chan []string
	verdict chan bool
}

func newGatedJudge() *gatedJudge {
	return &gatedJudge{called: make(chan []string, 4), verdict: make(chan bool)}
}

func (j *gatedJudge) Related(_ context.Context, pending []string, _ string) (bool, error) {
	j.called <- pending
	return <-j.verdict, nil
}

// judged waits for the judge to be asked, bounded so a change that skips
// the judge fails with a reason rather than at the package timeout.
func judged(t *testing.T, j *gatedJudge) []string {
	t.Helper()
	select {
	case pending := <-j.called:
		return pending
	case <-time.After(3 * time.Second):
		t.Fatal("the judge was never asked")
		return nil
	}
}

// deliver hands the judge its verdict, bounded in the same way.
func deliver(t *testing.T, j *gatedJudge, related bool) {
	t.Helper()
	select {
	case j.verdict <- related:
	case <-time.After(3 * time.Second):
		t.Fatal("nothing took the judge's verdict")
	}
}

type acquired struct {
	lease *Lease
	d     Disposition
}

func acquireAsync(g *TurnGate, key, turnID, text string) <-chan acquired {
	return acquireAsyncCtx(context.Background(), g, key, turnID, text)
}

func acquireAsyncCtx(ctx context.Context, g *TurnGate, key, turnID, text string) <-chan acquired {
	out := make(chan acquired, 1)
	go func() {
		l, d := g.Acquire(ctx, key, turnID, text)
		out <- acquired{l, d}
	}()
	return out
}

func mustAcquire(t *testing.T, ch <-chan acquired, what string) acquired {
	t.Helper()
	select {
	case a := <-ch:
		return a
	case <-time.After(3 * time.Second):
		t.Fatalf("%s: never admitted; the conversation is stuck", what)
		return acquired{}
	}
}

// raceGate is a smart gate with a short learned window, or none, so a
// test is not held up by the window a burst earns.
func raceGate(j RelatednessJudge, learn bool) *TurnGate {
	window := 20 * time.Millisecond
	if !learn {
		window = -1
	}
	return NewTurnGate(QueueSmart, 0, slog.New(slog.DiscardHandler)).WithJudge(j).WithBurst(window, 0)
}

// A message judged while its conversation finishes every turn must still
// be answered, whichever way the judge decides.
func TestSmartJudgedMessageRunsWhenTheConversationWentIdle(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		learn   bool
		related bool
	}{
		{"idle session kept, unrelated", true, false},
		{"idle session kept, related", true, true},
		{"idle session forgotten, unrelated", false, false},
		{"idle session forgotten, related", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			j := newGatedJudge()
			g := raceGate(j, tc.learn)
			const key = "s"

			a := mustAcquire(t, acquireAsync(g, key, "a", "first"), "first")
			bCh := acquireAsync(g, key, "b", "second")
			waitForWaiter(t, g, key)
			cCh := acquireAsync(g, key, "c", "third")
			judged(t, j) // c is being judged against b

			a.lease.Release()
			b := mustAcquire(t, bCh, "second")
			if b.d != Admitted {
				t.Fatalf("second got %v", b.d)
			}
			b.lease.Release()
			waitIdle(t, g, key)

			deliver(t, j, tc.related)
			c := mustAcquire(t, cCh, "third")
			if c.d != Admitted || c.lease == nil {
				t.Fatalf("third got %v; a message judged after its conversation went idle must run", c.d)
			}
			if len(c.lease.Batch) != 1 || c.lease.Batch[0] != "third" {
				t.Errorf("third ran with batch %v", c.lease.Batch)
			}
			c.lease.Release()

			d := mustAcquire(t, acquireAsync(g, key, "d", "fourth"), "fourth")
			if d.d != Admitted {
				t.Fatalf("a later message got %v; the conversation is wedged", d.d)
			}
			d.lease.Release()
		})
	}
}

// A related verdict folds only into the waiter it was given. If that
// waiter ran while the judge thought, a newer one in its place is a
// different message the judge never saw.
func TestSmartFoldsOnlyIntoTheWaiterItJudged(t *testing.T) {
	t.Parallel()
	j := newGatedJudge()
	g := raceGate(j, true)
	const key = "s"

	a := mustAcquire(t, acquireAsync(g, key, "a", "first"), "first")
	bCh := acquireAsync(g, key, "b", "second")
	waitForWaiter(t, g, key)
	cCh := acquireAsync(g, key, "c", "third")
	if pending := judged(t, j); len(pending) != 1 || pending[0] != "second" {
		t.Fatalf("judged against %v", pending)
	}

	a.lease.Release()
	b := mustAcquire(t, bCh, "second")
	fCh := acquireAsync(g, key, "f", "unrelated newcomer")
	waitForWaiter(t, g, key)

	deliver(t, j, true)
	// Settled means folded into the newcomer or queued behind it; either
	// way, before the newcomer can run.
	deadline := time.Now().Add(3 * time.Second)
	for {
		g.mu.Lock()
		queued := len(g.sessions[key].waiters)
		g.mu.Unlock()
		if queued == 2 || len(cCh) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the third message never settled after its verdict")
		}
		time.Sleep(2 * time.Millisecond)
	}
	b.lease.Release()
	f := mustAcquire(t, fCh, "newcomer")
	if f.d != Admitted {
		t.Fatalf("newcomer got %v", f.d)
	}
	if len(f.lease.Batch) != 1 {
		t.Errorf("newcomer's turn = %v; the third message folded into a waiter it was never judged against", f.lease.Batch)
	}
	f.lease.Release()
	c := mustAcquire(t, cCh, "third")
	if c.d != Admitted || c.lease == nil || len(c.lease.Batch) != 1 {
		t.Fatalf("third got %v; it must run as its own turn", c.d)
	}
	c.lease.Release()
}

// A caller that gives up while its message is being judged is dropped,
// even if the conversation has gone idle by the time the verdict lands,
// and the conversation still answers the next message.
func TestSmartDropsAMessageCancelledWhileJudged(t *testing.T) {
	t.Parallel()
	for _, learn := range []bool{true, false} {
		j := newGatedJudge()
		g := raceGate(j, learn)
		const key = "s"

		a := mustAcquire(t, acquireAsync(g, key, "a", "first"), "first")
		bCh := acquireAsync(g, key, "b", "second")
		waitForWaiter(t, g, key)
		ctx, cancel := context.WithCancel(context.Background())
		cCh := acquireAsyncCtx(ctx, g, key, "c", "third")
		judged(t, j)
		cancel()

		a.lease.Release()
		b := mustAcquire(t, bCh, "second")
		b.lease.Release()
		waitIdle(t, g, key)

		deliver(t, j, false)
		c := mustAcquire(t, cCh, "third")
		if c.d != Dropped || c.lease != nil {
			t.Fatalf("learn=%v: a cancelled message got %v with lease %v; it must be dropped", learn, c.d, c.lease)
		}
		d := mustAcquire(t, acquireAsync(g, key, "d", "fourth"), "fourth")
		if d.d != Admitted {
			t.Fatalf("learn=%v: a later message got %v; the conversation is wedged", learn, d.d)
		}
		d.lease.Release()
	}
}
