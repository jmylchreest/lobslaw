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
// the gate heartbeats at a third of it and gives ownership up once two
// thirds have passed without a successful heartbeat, so it stops before
// any other node could see the lease expire.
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
	interval := g.ttl / leaseHeartbeatDivisor
	stale := g.ttl * leaseStaleNumerator / leaseHeartbeatDivisor
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var (
		lease   Lease
		held    bool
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
		if held {
			if lease != nil {
				hctx, cancel := context.WithTimeout(ctx, interval)
				err := lease.Heartbeat(hctx)
				cancel()
				switch {
				case err == nil:
					renewed = time.Now()
				case ctx.Err() != nil:
					return
				case errors.Is(err, ErrLeaseLost):
					drop("taken over", err)
				case time.Since(renewed) >= stale:
					drop("heartbeat failing past the safety margin", err)
				default:
					g.log.Debug("singleton lease heartbeat failed; retrying", "name", g.name, "err", err)
				}
			}
		} else {
			actx, cancel := context.WithTimeout(ctx, interval)
			l, err := g.lessor.Acquire(actx, g.name)
			cancel()
			switch {
			case err == nil:
				held, lease, renewed = true, l, time.Now()
				g.log.Info("singleton lease acquired", "name", g.name)
				g.publish(true)
			case ctx.Err() != nil:
				return
			default:
				g.log.Debug("singleton lease not acquired", "name", g.name, "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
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

// The heartbeat runs at ttl/3 and ownership is dropped at 2*ttl/3
// without a renewal, leaving a third of the TTL as margin against clock
// skew and a slow apply before another node may take the lease over.
const (
	leaseHeartbeatDivisor = 3
	leaseStaleNumerator   = 2
)
