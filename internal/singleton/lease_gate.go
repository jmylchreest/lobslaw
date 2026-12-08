package singleton

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// Lessor issues the cluster lease a LeaseGate holds. The node adapts
// memory.LeaseService to it; the two packages cannot import each other.
type Lessor interface {
	// Acquire takes key for this node, or fails while another node holds
	// it. A nil Lease with a nil error means there is no cluster to
	// coordinate with, and the caller owns key outright.
	Acquire(ctx context.Context, key string) (Lease, error)
}

// Lease is one held claim. Heartbeat extends it and reports loss;
// Release gives it up early.
type Lease interface {
	Heartbeat(ctx context.Context) error
	Release(ctx context.Context)
}

// ErrLeaseLost is what a Lease's Heartbeat wraps when another node has
// taken the claim over. Lessors map their own loss error onto it.
var ErrLeaseLost = errors.New("singleton: lease lost")

// LeaseGate is a Gate for one name backed by its own cluster lease,
// rather than by raft leadership. It suits work tied to node-local
// state, such as a daemon whose data directory lives on one host: a
// leader election must not move it, and a node that cannot reach the
// cluster must stop it before another node can take over.
type LeaseGate struct {
	name   string
	lessor Lessor
	ttl    time.Duration
	log    *slog.Logger

	mu          sync.Mutex
	owned       bool
	subscribers map[chan bool]struct{}
}

// NewLeaseGate builds a gate for name. ttl must be the lease's own TTL:
// the gate heartbeats every sixth of it and gives ownership up once a
// third has passed since the last renewal started, wherever that renewal
// is. The work it guards then has the rest of the TTL, less clock skew,
// to stop before any other node could see the lease expire.
func NewLeaseGate(name string, lessor Lessor, ttl time.Duration, log *slog.Logger) *LeaseGate {
	if log == nil {
		log = slog.Default()
	}
	return &LeaseGate{
		name:        name,
		lessor:      lessor,
		ttl:         ttl,
		log:         log,
		subscribers: make(map[chan bool]struct{}),
	}
}

// Owned reports whether this node holds the lease for name. Any other
// name is never owned: the gate answers for one lease only.
func (g *LeaseGate) Owned(name string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return name == g.name && g.owned
}

// Watch subscribes to ownership transitions, seeded with the current state.
func (g *LeaseGate) Watch(name string) <-chan bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	ch := make(chan bool, 1)
	ch <- name == g.name && g.owned
	if name == g.name {
		g.subscribers[ch] = struct{}{}
	}
	return ch
}

// Unwatch removes a subscription. Safe for a channel never registered.
func (g *LeaseGate) Unwatch(_ string, ch <-chan bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for sub := range g.subscribers {
		if (<-chan bool)(sub) == ch {
			delete(g.subscribers, sub)
			close(sub)
			return
		}
	}
}

// Run acquires and holds the lease until ctx ends, then releases it.
// It retries acquisition every heartbeat interval while another node
// holds it, and publishes every change of ownership to watchers.
func (g *LeaseGate) Run(ctx context.Context) {
	interval := LeaseHeartbeatEvery(g.ttl)
	stale := LeaseStaleAfter(g.ttl)
	timer := time.NewTimer(0)
	defer timer.Stop()

	var (
		lease Lease
		held  bool
		// renewed is when the last successful acquire or heartbeat
		// started: the lessor stamps the expiry then, not when it lands.
		renewed time.Time
	)
	drop := func(reason string, err error) {
		g.log.Warn("singleton lease given up", "name", g.name, "reason", reason, "err", err)
		held, lease = false, nil
		g.publish(false)
	}
	defer func() {
		if held {
			g.publish(false)
			if lease != nil {
				// The parent context is done; release on a fresh one so
				// the next node need not wait out the TTL.
				rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), interval)
				lease.Release(rctx)
				cancel()
			}
		}
	}()

	for {
		attempt := time.Now()
		if held && lease != nil && !attempt.Before(renewed.Add(stale)) {
			drop("no heartbeat landed within the safety margin", nil)
		}
		switch {
		case held && lease != nil:
			err := heartbeat(ctx, lease, renewed.Add(stale))
			switch {
			case err == nil:
				renewed = attempt
			case ctx.Err() != nil:
				return
			case errors.Is(err, ErrLeaseLost):
				drop("taken over", err)
			case !time.Now().Before(renewed.Add(stale)):
				drop("no heartbeat landed within the safety margin", err)
			default:
				g.log.Debug("singleton lease heartbeat failed; retrying", "name", g.name, "err", err)
			}
		case !held:
			actx, cancel := context.WithTimeout(ctx, interval)
			l, err := g.lessor.Acquire(actx, g.name)
			cancel()
			switch {
			case err == nil:
				held, lease, renewed = true, l, attempt
				g.log.Info("singleton lease acquired", "name", g.name)
				g.publish(true)
			case ctx.Err() != nil:
				return
			default:
				g.log.Debug("singleton lease not acquired", "name", g.name, "err", err)
			}
		}
		// The next heartbeat, or the margin running out, whichever is
		// first: a renewal that started off the heartbeat grid must not
		// leave a failed one judged a whole interval late.
		next := attempt.Add(interval)
		if held && lease != nil {
			next = earliest(next, renewed.Add(stale))
		}
		timer.Reset(time.Until(next))
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

func earliest(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// Hold runs work while this node holds the lease, as Run does with the
// gate, and keeps the lease until work has returned. Work and the gate
// would otherwise see ctx end together, and the gate could release the
// lease while work was still stopping, letting another node start its
// own copy. If work never returns the lease is never released: it
// lapses once this process stops heartbeating, which is the safe way
// for an unconfirmed stop to end.
func (g *LeaseGate) Hold(ctx context.Context, log *slog.Logger, work func(context.Context) error) error {
	gctx, stop := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	go func() {
		defer close(done)
		g.Run(gctx)
	}()
	err := Run(ctx, g, g.name, log, work)
	stop()
	<-done
	return err
}

// heartbeat renews lease, waiting no later than deadline. A renewal
// still running then could not save the margin anyway, and a lessor
// that ignores its context must not keep the gate owned past it.
func heartbeat(ctx context.Context, lease Lease, deadline time.Time) error {
	hctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	errc := make(chan error, 1)
	go func() { errc <- lease.Heartbeat(hctx) }()
	select {
	case err := <-errc:
		return err
	case <-hctx.Done():
		return hctx.Err()
	}
}

func (g *LeaseGate) publish(owned bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if owned == g.owned {
		return
	}
	g.owned = owned
	for sub := range g.subscribers {
		select {
		case <-sub:
		default:
		}
		sub <- owned
	}
}

// LeaseHeartbeatEvery is how often a gate with this TTL heartbeats.
func LeaseHeartbeatEvery(ttl time.Duration) time.Duration { return ttl / leaseHeartbeatDivisor }

// LeaseStaleAfter is how long after the last renewal started a gate
// with this TTL gives ownership up. Whatever the gate guards must stop
// within ttl less this, less clock skew between nodes.
func LeaseStaleAfter(ttl time.Duration) time.Duration { return ttl / leaseStaleDivisor }

// A heartbeat every sixth of the TTL and a give-up at a third tolerate
// one failed heartbeat, and leave two thirds of the TTL for the guarded
// work to stop and for clock skew.
const (
	leaseHeartbeatDivisor = 6
	leaseStaleDivisor     = 3
)
