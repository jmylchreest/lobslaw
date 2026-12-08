package singleton

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const testTTL = 30 * time.Second

var errHeld = errors.New("held by another node")

// fakeLessor hands out one lease at a time; tests steer it by setting
// what the next Acquire and Heartbeat return.
type fakeLessor struct {
	mu        sync.Mutex
	acquire   error
	heartbeat error
	released  int
	acquired  int
}

func (f *fakeLessor) Acquire(context.Context, string) (Lease, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.acquire != nil {
		return nil, f.acquire
	}
	f.acquired++
	return fakeLease{f}, nil
}

func (f *fakeLessor) set(acquire, heartbeat error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acquire, f.heartbeat = acquire, heartbeat
}

func (f *fakeLessor) counts() (acquired, released int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.acquired, f.released
}

type fakeLease struct{ f *fakeLessor }

func (l fakeLease) Heartbeat(context.Context) error {
	l.f.mu.Lock()
	defer l.f.mu.Unlock()
	return l.f.heartbeat
}

func (l fakeLease) Release(context.Context) {
	l.f.mu.Lock()
	defer l.f.mu.Unlock()
	l.f.released++
}

func startGate(t *testing.T, lessor Lessor) (*LeaseGate, context.CancelFunc, chan struct{}) {
	t.Helper()
	g := NewLeaseGate("signal", lessor, testTTL, nil)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		g.Run(ctx)
		close(done)
	}()
	return g, cancel, done
}

func TestLeaseGateAcquiresAndReleasesOnStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		lessor := &fakeLessor{}
		g, cancel, done := startGate(t, lessor)
		synctest.Wait()
		if !g.Owned("signal") {
			t.Fatal("gate not owned after a successful acquire")
		}
		if g.Owned("other") {
			t.Fatal("gate answers for a name it does not hold")
		}
		cancel()
		<-done
		if g.Owned("signal") {
			t.Fatal("gate still owned after Run returned")
		}
		if _, released := lessor.counts(); released != 1 {
			t.Fatalf("released %d times, want 1", released)
		}
	})
}

func TestLeaseGateWaitsWhileHeldElsewhere(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		lessor := &fakeLessor{acquire: errHeld}
		g, cancel, done := startGate(t, lessor)
		defer func() { cancel(); <-done }()
		ch := g.Watch("signal")
		defer g.Unwatch("signal", ch)
		if <-ch {
			t.Fatal("seeded as owned while another node holds the lease")
		}
		time.Sleep(testTTL)
		synctest.Wait()
		if g.Owned("signal") {
			t.Fatal("owned while another node holds the lease")
		}
		lessor.set(nil, nil)
		time.Sleep(testTTL / leaseHeartbeatDivisor)
		synctest.Wait()
		if !<-ch {
			t.Fatal("watcher not told of the acquire")
		}
	})
}

func TestLeaseGateDropsOwnershipWhenTakenOver(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		lessor := &fakeLessor{}
		g, cancel, done := startGate(t, lessor)
		defer func() { cancel(); <-done }()
		synctest.Wait()
		ch := g.Watch("signal")
		defer g.Unwatch("signal", ch)
		<-ch

		lessor.set(errHeld, ErrLeaseLost)
		time.Sleep(testTTL / leaseHeartbeatDivisor)
		synctest.Wait()
		if owned := <-ch; owned {
			t.Fatal("watcher not told of the loss")
		}
		if g.Owned("signal") {
			t.Fatal("still owned after the lease was taken over")
		}
	})
}

// A heartbeat that keeps failing without a definite loss (no raft
// leader, say) must give ownership up before the TTL could let another
// node take the lease, never after.
func TestLeaseGateDropsOwnershipBeforeTheLeaseCouldExpire(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		lessor := &fakeLessor{}
		g, cancel, done := startGate(t, lessor)
		defer func() { cancel(); <-done }()
		synctest.Wait()

		lessor.set(errHeld, errors.New("no leader"))
		start := time.Now()
		time.Sleep(testTTL / leaseHeartbeatDivisor)
		synctest.Wait()
		if !g.Owned("signal") {
			t.Fatal("one failed heartbeat dropped ownership; it should retry inside the margin")
		}
		for g.Owned("signal") {
			time.Sleep(time.Second)
			synctest.Wait()
		}
		if held := time.Since(start); held >= testTTL {
			t.Fatalf("ownership held %s after the last renewal, not less than the %s TTL", held, testTTL)
		}
	})
}

// stampingLessor stamps the lease's expiry when a heartbeat starts, as
// memory.LeaseService does, and takes latency to answer, ignoring its
// context as a stuck apply would. One heartbeat succeeds; then the node
// is cut off and every later one fails.
type stampingLessor struct {
	latency time.Duration

	mu       sync.Mutex
	renewals int
	expiry   time.Time
}

func (l *stampingLessor) Acquire(context.Context, string) (Lease, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.expiry = time.Now().Add(testTTL)
	return stampingLease{l}, nil
}

func (l *stampingLessor) expiresAt() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.expiry
}

type stampingLease struct{ l *stampingLessor }

func (s stampingLease) Heartbeat(context.Context) error {
	stamp := time.Now().Add(testTTL)
	time.Sleep(s.l.latency)
	s.l.mu.Lock()
	defer s.l.mu.Unlock()
	if s.l.renewals > 0 {
		return errors.New("partitioned")
	}
	s.l.renewals++
	s.l.expiry = stamp
	return nil
}

func (stampingLease) Release(context.Context) {}

// However slow the heartbeat, ownership goes a third of the TTL after
// the last renewal started, leaving the rest of the TTL before another
// node could take the lease.
func TestLeaseGateMarginHoldsWhateverTheHeartbeatLatency(t *testing.T) {
	t.Parallel()
	for _, latency := range []time.Duration{0, 3 * time.Second, 9 * time.Second, time.Hour} {
		t.Run(latency.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				lessor := &stampingLessor{latency: latency}
				g, cancel, done := startGate(t, lessor)
				defer func() {
					cancel()
					<-done
					time.Sleep(latency) // an abandoned heartbeat finishing
				}()
				synctest.Wait()
				ch := g.Watch("signal")
				defer g.Unwatch("signal", ch)
				if !<-ch {
					t.Fatal("not owned after acquiring")
				}
				if <-ch {
					t.Fatal("ownership reported again instead of lost")
				}
				margin := time.Until(lessor.expiresAt())
				if want := testTTL - LeaseStaleAfter(testTTL); margin < want {
					t.Fatalf("ownership given up %s before the lease expires, want at least %s", margin, want)
				}
			})
		})
	}
}

// offGridLessor takes just over a heartbeat interval to acquire, so the
// next renewal starts off the heartbeat grid. One heartbeat succeeds;
// the rest fail at once, as with no raft leader.
type offGridLessor struct {
	mu       sync.Mutex
	renewals int
	renewed  time.Time
}

func (l *offGridLessor) Acquire(context.Context, string) (Lease, error) {
	time.Sleep(LeaseHeartbeatEvery(testTTL) + time.Millisecond)
	return offGridLease{l}, nil
}

func (l *offGridLessor) lastRenewal() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.renewed
}

type offGridLease struct{ l *offGridLessor }

func (o offGridLease) Heartbeat(context.Context) error {
	o.l.mu.Lock()
	defer o.l.mu.Unlock()
	if o.l.renewals > 0 {
		return errors.New("no leader")
	}
	o.l.renewals++
	o.l.renewed = time.Now()
	return nil
}

func (offGridLease) Release(context.Context) {}

// Heartbeats that fail fast are not judged only on the heartbeat grid:
// ownership goes when the margin runs out, not up to an interval later.
func TestLeaseGateGivesUpOnTimeOffTheHeartbeatGrid(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		lessor := &offGridLessor{}
		g, cancel, done := startGate(t, lessor)
		defer func() { cancel(); <-done }()
		ch := g.Watch("signal")
		defer g.Unwatch("signal", ch)
		for !<-ch {
		}
		if <-ch {
			t.Fatal("ownership reported again instead of lost")
		}
		if held := time.Since(lessor.lastRenewal()); held > LeaseStaleAfter(testTTL) {
			t.Fatalf("ownership given up %s after the last renewal started, past the %s margin", held, LeaseStaleAfter(testTTL))
		}
	})
}

// releaseLessor records when its lease is released.
type releaseLessor struct {
	mu       sync.Mutex
	released time.Time
}

func (l *releaseLessor) Acquire(context.Context, string) (Lease, error) { return releaseLease{l}, nil }

func (l *releaseLessor) releasedAt() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.released
}

type releaseLease struct{ l *releaseLessor }

func (releaseLease) Heartbeat(context.Context) error { return nil }

func (r releaseLease) Release(context.Context) {
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	r.l.released = time.Now()
}

// On shutdown the lease outlasts the work it guards: a workload that
// takes a while to stop, as signal-cli does in its grace period, is
// stopped and has returned before another node may take the lease.
func TestHoldReleasesTheLeaseOnlyAfterWorkHasStopped(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const drain = 10 * time.Second
		lessor := &releaseLessor{}
		g := NewLeaseGate("signal", lessor, testTTL, nil)
		var (
			mu      sync.Mutex
			started bool
			stopped time.Time
		)
		work := func(ctx context.Context) error {
			mu.Lock()
			started = true
			mu.Unlock()
			<-ctx.Done()
			time.Sleep(drain) // stopping takes a while
			mu.Lock()
			stopped = time.Now()
			mu.Unlock()
			return ctx.Err()
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- g.Hold(ctx, nil, work) }()
		synctest.Wait()
		mu.Lock()
		running := started
		mu.Unlock()
		if !running {
			t.Fatal("work did not start with the lease held")
		}
		cancel()
		synctest.Wait()
		if !lessor.releasedAt().IsZero() {
			t.Fatal("lease released while the work was still stopping")
		}
		<-done
		mu.Lock()
		defer mu.Unlock()
		if released := lessor.releasedAt(); released.IsZero() || released.Before(stopped) {
			t.Fatalf("lease released at %v, work stopped at %v; want the release after", released, stopped)
		}
	})
}
