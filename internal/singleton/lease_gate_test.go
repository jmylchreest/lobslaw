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
