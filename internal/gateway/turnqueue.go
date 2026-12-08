package gateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
)

// A turn is Load history → run the agent (seconds, with tool loops) →
// Append. Nothing made that atomic, and in webhook mode every update
// arrives on its own net/http goroutine. Two messages during one turn
// both read the same prior history and both append, so the transcript
// interleaves and duplicates — and now that sessions are durable, the
// corruption is durable too rather than evaporating with the cache.
//
// Polling mode never had this: dispatchUpdate is called in a plain
// loop, so updates were already serialised there. The gate makes the
// two paths agree instead of leaving correctness dependent on which
// transport an operator chose.
//
// It also answers the ordinary human habit of sending three short
// messages in a row, which previously raced with itself.

// QueueMode decides what happens to a message that arrives while a
// turn is already running for the same session.
type QueueMode string

const (
	// QueueSerial queues behind the in-flight turn and runs in
	// arrival order. The safe default: nothing is dropped, nothing
	// interleaves.
	QueueSerial QueueMode = "serial"

	// QueueLatest keeps only the newest queued message and discards
	// the ones it overtook. For deployments where a stale question is
	// worse than a missing one.
	QueueLatest QueueMode = "latest"

	// QueueDebounce holds briefly and folds consecutive messages into
	// a single turn. Matches how people actually type — three
	// fragments become one turn with one reply, rather than three
	// turns racing to answer half a thought each.
	QueueDebounce QueueMode = "debounce"

	// QueueOff drops messages that arrive mid-turn. The caller is
	// expected to tell the user something is still running.
	QueueOff QueueMode = "off"

	// QueueSmart is debounce with the decision made by reading the
	// messages instead of watching a clock.
	//
	// "what about rain? wind?" then "sunset? sunrise?" is one question
	// typed in two bursts. "what about rain? wind?" then "also cancel
	// the 3pm meeting" is two, and debounce folds both because four
	// seconds cannot tell them apart — losing the second in the
	// direction that matters.
	//
	// Falls back to folding when the judge is absent, errors or times
	// out. Debounce is the behaviour this mode is a refinement of, so
	// a classification outage costs precision, never a message.
	QueueSmart QueueMode = "smart"
)

// DefaultDebounce is the fold window when debounce mode is on and the
// operator has not chosen one.
const DefaultDebounce = 3 * time.Second

// ParseQueueMode maps config text to a mode, defaulting to serial.
// Serial rather than the operator's likely intent, because the modes
// that drop messages should never be reached by a typo.
func ParseQueueMode(s string) QueueMode {
	switch QueueMode(strings.ToLower(strings.TrimSpace(s))) {
	case QueueLatest:
		return QueueLatest
	case QueueSmart:
		return QueueSmart
	case QueueDebounce:
		return QueueDebounce
	case QueueOff:
		return QueueOff
	default:
		return QueueSerial
	}
}

// IsValid reports whether s names a real mode. Config validation uses
// this so a typo fails at boot rather than silently becoming serial.
func (m QueueMode) IsValid() bool {
	switch m {
	case QueueSerial, QueueLatest, QueueDebounce, QueueOff, QueueSmart:
		return true
	}
	return false
}

// Disposition is what the gate decided about one inbound message.
type Disposition int

const (
	// Admitted means this caller owns the session and must run the
	// turn, then call Lease.Release.
	Admitted Disposition = iota

	// Folded means the message was merged into another caller's turn.
	// This caller must NOT run a turn and must not reply — the turn
	// that absorbed it answers for both.
	Folded

	// Dropped means the message was discarded: QueueOff during a
	// turn, or overtaken under QueueLatest. The caller should tell
	// the user, since nothing else will.
	Dropped
)

// Lease is ownership of a session for the duration of one turn.
type Lease struct {
	gate *TurnGate
	key  string

	ctx    context.Context
	cancel context.CancelCauseFunc
	lost   chan struct{}

	// cluster is the raft-backed lease, nil when no leaser is wired.
	cluster LeaseHandle
	// log is captured at mint. The heartbeat goroutine must not read
	// l.gate: Release nils it, and that is a write racing the read.
	log *slog.Logger
	// stopBeat ends the heartbeat goroutine on release.
	stopBeat chan struct{}
	beatOnce sync.Once

	// Batch is every message this turn is answering: the one that was
	// admitted, plus any folded into it while it waited. Callers must
	// use this rather than the message they arrived with, or a folded
	// fragment is silently ignored.
	Batch        []string
	BatchTurnIDs []string

	// Superseded counts messages dropped under QueueLatest to let
	// this turn run. Callers may mention it; the count exists so the
	// discard is at least observable.
	Superseded int
}

// Context carries lease loss to work that must stop before another node takes over.
func (l *Lease) Context() context.Context { return l.ctx }

// leaseExecutionError preserves ownership loss when a runner returns context.Canceled.
func leaseExecutionError(ctx context.Context, err error) error {
	if turn.LeaseLost(ctx) {
		if cause := context.Cause(ctx); errors.Is(cause, ErrLeaseLost) {
			return cause
		}
		return ErrLeaseLost
	}
	return err
}

// Release hands the session to the next waiter. Safe to call once;
// further calls are no-ops so a deferred Release after an early
// return cannot double-release.
func (l *Lease) Release() {
	if l == nil || l.gate == nil {
		return
	}
	g := l.gate
	l.gate = nil
	if l.cancel != nil {
		l.cancel(nil)
	}

	// Stop heartbeating before releasing, or a beat in flight can
	// re-extend a lease we have just given up.
	if l.stopBeat != nil {
		l.beatOnce.Do(func() { close(l.stopBeat) })
	}
	if l.cluster != nil {
		// Deliberately not the turn's context: that is usually dead by
		// the time a turn finishes, and releasing is what lets the
		// user's next message start immediately instead of waiting out
		// the lease TTL.
		l.cluster.Release(context.WithoutCancel(context.Background()))
	}
	g.release(l.key)
}

// TurnGate serialises turns per session.
//
// Two layers, because they answer different questions. The in-process
// queue decides what happens to a message that arrives mid-turn on
// THIS node — fold it, drop it, or wait — and is where the queue modes
// live. The cluster lease, when a leaser is wired, decides whether
// this node may run the conversation at all. A single node needs only
// the first; two gateways serving one conversation need both.
type TurnGate struct {
	mode     QueueMode
	debounce time.Duration
	log      *slog.Logger

	// leaser is the cluster half. Nil leaves the gate in-process
	// only, which is right for a single node and is also what every
	// existing test gets.
	leaser SessionLeaser
	// heartbeat is how often a held lease is extended. Must be well
	// inside the lease TTL, or a long turn loses its lease to a peer
	// that reasonably concluded this node had died.
	heartbeat time.Duration

	// burstWindow is what a detected burst sets, and burstReset is how
	// long a conversation must go without one before the learned
	// window decays. Both take their defaults when zero.
	burstWindow time.Duration
	burstReset  time.Duration

	// judge decides whether an arriving message continues the one
	// being collected. Only consulted in QueueSmart; nil there falls
	// back to folding, which is debounce.
	judge RelatednessJudge

	mu       sync.Mutex
	sessions map[string]*gateState
}

// WithBurst tunes the learned window.
//
// A NEGATIVE window disables the learning outright, leaving the
// configured debounce as the only one — expressible because "never
// learn" and "learn the default" are different intentions and zero
// already means the latter.
func (g *TurnGate) WithBurst(window, reset time.Duration) *TurnGate {
	switch {
	case window < 0:
		g.burstWindow = 0
	case window > 0:
		g.burstWindow = window
	}
	if reset > 0 {
		g.burstReset = reset
	}
	return g
}

// WithJudge attaches the relatedness judge QueueSmart consults.
//
// Optional and chainable like WithLeaser, so a gate without one still
// works — as debounce, which is the mode smart refines.
func (g *TurnGate) WithJudge(j RelatednessJudge) *TurnGate {
	g.judge = j
	return g
}

type gateState struct {
	running bool
	// waiters keeps continuations in FIFO order alongside the mode's ordinary messages.
	waiters []*waiter

	// burstWindow is the window this conversation EARNED by having a
	// message arrive while it was busy. Zero means instant, which is
	// where every session starts.
	burstWindow time.Duration
	// lastBurst is when that last happened, so the memory can decay.
	lastBurst time.Time
}

type waiter struct {
	// noFold keeps media and other caller-owned payloads in their own turn.
	noFold       bool
	continuation bool
	ready        chan Disposition
	turnID       string
	batch        []string
	batchTurnIDs []string
	superseded   int
}

// WithLeaser attaches the cluster half. Returns the gate for chaining
// at construction; not safe to call once turns are running.
func (g *TurnGate) WithLeaser(l SessionLeaser, heartbeat time.Duration) *TurnGate {
	g.leaser = l
	if heartbeat > 0 {
		g.heartbeat = heartbeat
	}
	return g
}

// NewTurnGate builds a gate. A zero debounce with QueueDebounce takes
// DefaultDebounce; debounce is ignored in every other mode. The gate
// is in-process until WithLeaser adds the cluster half.
func NewTurnGate(mode QueueMode, debounce time.Duration, log *slog.Logger) *TurnGate {
	if !mode.IsValid() {
		mode = QueueSerial
	}
	// debounce without a window is not debounce, so it keeps its
	// default. smart starts INSTANT and learns a window only from a
	// conversation that shows it bursts — the window is the whole
	// latency cost, and lone messages are the common case.
	if mode == QueueDebounce && debounce <= 0 {
		debounce = DefaultDebounce
	}
	if log == nil {
		log = slog.Default()
	}
	return &TurnGate{
		mode:        mode,
		debounce:    debounce,
		log:         log,
		heartbeat:   DefaultHeartbeat,
		burstWindow: DefaultBurstWindow,
		burstReset:  DefaultBurstReset,
		// Overridable via WithBurst; the defaults are what a gate
		// built by an older caller gets.
		sessions: make(map[string]*gateState),
	}
}

// DefaultHeartbeat is a third of the default lease TTL, so two beats
// can be lost before a peer concludes this node is gone.
const DefaultHeartbeat = 30 * time.Second

// Acquire decides what happens to one inbound message and, when the
// answer is Admitted, blocks until this caller owns the session.
//
// text is the message body, carried so that debounce and latest can
// fold or replace it; the returned Lease.Batch is what the turn must
// actually answer.
//
// A cancelled ctx while queued yields Dropped: the user's client has
// gone, and running a turn to answer nobody costs tokens and may
// still write to the transcript.
func (g *TurnGate) Acquire(ctx context.Context, key, turnID, text string) (*Lease, Disposition) {
	return g.acquire(ctx, key, turnID, text, false)
}

// acquireContinuation queues a resumed leg without folding or queue-policy eviction.
func (g *TurnGate) acquireContinuation(ctx context.Context, key, turnID string) (*Lease, Disposition) {
	if ctx.Err() != nil {
		return nil, Dropped
	}
	return g.acquireTurn(ctx, key, turnID, "", true, true)
}

// acquire keeps payload-bearing requests separate; dropping modes still reject them.
func (g *TurnGate) acquire(ctx context.Context, key, turnID, text string, noFold bool) (*Lease, Disposition) {
	return g.acquireTurn(ctx, key, turnID, text, noFold, false)
}

func (g *TurnGate) acquireTurn(ctx context.Context, key, turnID, text string, noFold, continuation bool) (*Lease, Disposition) {
	g.mu.Lock()

	st := g.sessions[key]
	if st == nil {
		st = &gateState{}
		g.sessions[key] = st
	}

	if !st.running {
		return g.startIdle(ctx, st, key, turnID, text, noFold, continuation)
	}

	// Past here the session is BUSY, so this message is the evidence a
	// window would have helped. Recorded for every mode that could use
	// one; the modes that cannot simply never read it.
	if g.mode == QueueSmart {
		g.noteBurst(st, time.Now())
	}

	if continuation {
		w := &waiter{noFold: true, continuation: true, ready: make(chan Disposition, 1), turnID: turnID}
		st.waiters = append(st.waiters, w)
		g.mu.Unlock()
		return g.wait(ctx, key, w)
	}

	switch g.mode {
	case QueueOff:
		g.mu.Unlock()
		return nil, Dropped

	case QueueDebounce:
		// Fold into whoever is already waiting; only start a new
		// waiter if nobody is.
		if !noFold && canFoldWaiters(st.waiters) {
			w := st.waiters[0]
			w.batch = append(w.batch, text)
			w.batchTurnIDs = append(w.batchTurnIDs, turnID)
			g.mu.Unlock()
			return nil, Folded
		}

	case QueueSmart:
		// Same shape as debounce, with the decision read from the
		// messages. The judge runs OUTSIDE the lock: it makes a
		// network call, and holding the gate across one would stall
		// every other conversation on this node.
		if !noFold && canFoldWaiters(st.waiters) {
			judged := st.waiters[0]
			pending := append([]string(nil), judged.batch...)
			g.mu.Unlock()
			related := g.foldsWith(ctx, pending, text)
			g.mu.Lock()
			// A caller that gave up while the judge thought is dropped
			// here, as wait would drop it: admitting it below would hand
			// its abandoned request a lease. The judge's own timeout is a
			// child context, so it never reaches this.
			if ctx.Err() != nil {
				g.mu.Unlock()
				return nil, Dropped
			}
			// Everything below is re-read, because the queue moved on
			// while the judge thought. A conversation that finished
			// every turn meanwhile has nobody left to admit this
			// message, so it starts the next turn itself.
			st = g.sessions[key]
			if st == nil {
				st = &gateState{}
				g.sessions[key] = st
			}
			if !st.running {
				return g.startIdle(ctx, st, key, turnID, text, noFold, false)
			}
			// Folded only into the waiter that was judged, and only
			// while it is still queued: one that has run would answer
			// nobody, and a newer waiter in its place is a message the
			// judge never saw. Waiters leave from the front or by
			// cancelling, so a judged waiter still queued is still first.
			if related && len(st.waiters) > 0 && st.waiters[0] == judged && canFoldWaiters(st.waiters) {
				judged.batch = append(judged.batch, text)
				judged.batchTurnIDs = append(judged.batchTurnIDs, turnID)
				g.mu.Unlock()
				return nil, Folded
			}
			// Unrelated, or the fold raced: queue it as its own turn.
			// NEVER dropped — hermes-agent's adapter takes the same
			// position, appending to queued_prompts when a redirect
			// does not land rather than discarding the message.
			w := &waiter{noFold: noFold, ready: make(chan Disposition, 1), turnID: turnID, batch: []string{text}, batchTurnIDs: []string{turnID}}
			st.waiters = append(st.waiters, w)
			g.mu.Unlock()
			return g.wait(ctx, key, w)
		}

	case QueueLatest:
		// Only ordinary messages can supersede one another; continuations keep their place.
		keep := st.waiters[:0]
		var dropped int
		for _, w := range st.waiters {
			if w.continuation {
				keep = append(keep, w)
				continue
			}
			w.ready <- Dropped
			dropped++
		}
		clear(st.waiters[len(keep):])
		st.waiters = keep
		w := &waiter{noFold: noFold, ready: make(chan Disposition, 1), turnID: turnID, batch: []string{text}, batchTurnIDs: []string{turnID}, superseded: dropped}
		st.waiters = append(st.waiters, w)
		g.mu.Unlock()
		return g.wait(ctx, key, w)
	}

	w := &waiter{noFold: noFold, ready: make(chan Disposition, 1), turnID: turnID, batch: []string{text}, batchTurnIDs: []string{turnID}}
	st.waiters = append(st.waiters, w)
	g.mu.Unlock()
	return g.wait(ctx, key, w)
}

// startIdle makes this message the owner of an idle session. Called with
// the lock held; returns with it released.
func (g *TurnGate) startIdle(ctx context.Context, st *gateState, key, turnID, text string, noFold, continuation bool) (*Lease, Disposition) {
	st.running = true
	// Read under the lock, before it is dropped: the window is
	// per-session state and decays on read.
	window := g.windowFor(st, time.Now())
	g.mu.Unlock()
	// A window applies to an idle session too, or the first
	// fragment of a burst always starts its own turn and only the
	// rest fold — which is the case the mode exists to prevent.
	//
	// Zero means start now. That is smart's default: the window
	// is the entire latency cost of these modes, and a session
	// that has never bursted should not pay it.
	if !noFold && (g.mode == QueueDebounce || g.mode == QueueSmart) && window > 0 {
		// Disposition comes from foldWindow, not from here. It used
		// to be a hardcoded Admitted, which was a lie the moment a
		// leaser refused: mint returns (nil, Dropped) when another
		// node holds the conversation, foldWindow passed the nil
		// lease up, and the caller — told Admitted — dereferenced
		// lease.Batch and panicked.
		return g.foldWindow(ctx, key, turnID, text, window)
	}
	return g.mint(ctx, key, turnID, []string{text}, []string{turnID}, 0, continuation)
}

// Non-foldable work stops later text overtaking it by folding into an earlier turn.
func canFoldWaiters(waiters []*waiter) bool {
	if len(waiters) == 0 {
		return false
	}
	for _, w := range waiters {
		if w.noFold {
			return false
		}
	}
	return true
}

// wait blocks until this waiter is handed the session or gives up.
func (g *TurnGate) wait(ctx context.Context, key string, w *waiter) (*Lease, Disposition) {
	select {
	case d := <-w.ready:
		if d != Admitted {
			return nil, d
		}
		// Handed the session, but the caller may have given up while
		// we were being handed it. Returning Admitted here would be
		// correct only if every caller released even on a context it
		// had already abandoned — and the obvious way to write such a
		// caller ("ctx dead? return") leaks the session forever.
		// Admitted therefore means the context was still live at
		// hand-off.
		if err := ctx.Err(); err != nil {
			g.release(key)
			return nil, Dropped
		}
		return g.mint(ctx, key, w.turnID, w.batch, w.batchTurnIDs, w.superseded, w.continuation)

	case <-ctx.Done():
		g.mu.Lock()
		found := false
		if st := g.sessions[key]; st != nil {
			for i, other := range st.waiters {
				if other == w {
					st.waiters = append(st.waiters[:i], st.waiters[i+1:]...)
					found = true
					break
				}
			}
		}
		g.mu.Unlock()
		if found {
			return nil, Dropped
		}

		// We were not in the queue, so something already took us out
		// of it and sent a verdict — release(), or a latest-mode
		// eviction, or a fold window. The send is buffered, so it
		// completed whether or not we were reading.
		//
		// If that verdict was Admitted we now own a session we are
		// about to abandon, and dropping it on the floor wedges the
		// conversation for good. Hand it on.
		if d := <-w.ready; d == Admitted {
			g.release(key)
		}
		return nil, Dropped
	}
}

// foldWindow holds an idle-session turn open for the debounce window
// so fragments typed straight after the first join the same turn.
//
// Returns mint's disposition rather than swallowing it. The lease is
// nil when the cluster leaser refused — another node owns this
// conversation — and a caller handed a nil lease with Admitted beside
// it will dereference it. That path panicked; see Acquire.
//
// Note what a Dropped here costs: the waiters folded below have
// already been told Folded, meaning "your text joined the turn in
// flight", and that turn now never runs. Their messages are lost.
// That is the same loss the non-folding path takes when mint drops —
// the leaser exists to make the OTHER node the one that answers — but
// it is worth seeing, because the fold told them otherwise first.
func (g *TurnGate) foldWindow(ctx context.Context, key, turnID, text string, window time.Duration) (*Lease, Disposition) {
	timer := time.NewTimer(window)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		// Still return a lease: we hold the session and must release
		// it. The caller sees a cancelled ctx and can abandon.
	}

	// Absorb what queued during the window.
	//
	// debounce takes everything; smart takes what belongs. Whatever
	// smart leaves stays queued and runs as its own turn, so a change
	// of subject typed during the window is answered separately
	// instead of being appended to an unrelated question.
	g.mu.Lock()
	batch := []string{text}
	batchTurnIDs := []string{turnID}
	var keep []*waiter
	st := g.sessions[key]
	if st != nil {
		waiters := st.waiters
		st.waiters = nil
		g.mu.Unlock()

		// Judged outside the lock — each call is a round trip, and
		// the gate is shared by every conversation on this node.
		mediaBarrier := false
		for _, w := range waiters {
			mediaBarrier = mediaBarrier || w.noFold
			joined := strings.Join(w.batch, "\n")
			if mediaBarrier || (g.mode == QueueSmart && !g.foldsWith(ctx, batch, joined)) {
				keep = append(keep, w)
				continue
			}
			batch = append(batch, w.batch...)
			batchTurnIDs = append(batchTurnIDs, w.batchTurnIDs...)
			w.ready <- Folded
		}

		g.mu.Lock()
		if st = g.sessions[key]; st != nil {
			// Prepended: anything that arrived while the judge was
			// thinking queued behind these, and answering in arrival
			// order is what serial promises and smart does not
			// contradict.
			st.waiters = append(keep, st.waiters...)
		}
	}
	g.mu.Unlock()
	return g.mint(ctx, key, turnID, batch, batchTurnIDs, 0, false)
}

// release hands the session to the next waiter, or marks it idle.
func (g *TurnGate) release(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()

	st := g.sessions[key]
	if st == nil {
		return
	}
	if len(st.waiters) == 0 {
		// Kept only while it remembers a burst — that memory is the
		// point, and everything else here is reconstructable from the
		// next message. Otherwise dropped, so a long-lived process
		// does not accumulate one map slot per conversation it has
		// ever seen.
		if g.worthKeeping(st, time.Now()) {
			st.running = false
			return
		}
		delete(g.sessions, key)
		return
	}

	next := st.waiters[0]
	st.waiters = st.waiters[1:]

	// Under debounce, everything still queued belongs to this turn:
	// they arrived while it was blocked, which is exactly the burst
	// the mode folds.
	if g.mode == QueueDebounce && !next.noFold {
		for len(st.waiters) > 0 && !st.waiters[0].noFold {
			w := st.waiters[0]
			st.waiters = st.waiters[1:]
			next.batch = append(next.batch, w.batch...)
			next.batchTurnIDs = append(next.batchTurnIDs, w.batchTurnIDs...)
			w.ready <- Folded
		}
	}
	next.ready <- Admitted
}

// Mode reports the configured queue mode, so callers can tailor what
// they tell the user about a dropped message.
func (g *TurnGate) Mode() QueueMode { return g.mode }

// The gate above serialises turns inside one process. A conversation
// can be reached from more than one at a time — a webhook and a REST
// client, or two gateways behind a load balancer — and those have
// different maps. SessionLeaser is the part that holds across nodes.

// ErrLeaseLost identifies cancellation caused by losing cluster conversation ownership.
var ErrLeaseLost = turn.ErrLeaseLost

// ErrLeaseUnavailable means the cluster lease for this conversation
// could not be taken. The adapter translates the memory package's
// sentinel onto this so the gateway need not import it.
var ErrLeaseUnavailable = errors.New("gateway: session lease unavailable")

// SessionLeaser takes cluster-wide ownership of a conversation for the
// duration of a turn. Nil disables the cluster half, which is correct
// for a single-node deployment: there is no second process to race.
type SessionLeaser interface {
	// AcquireLease returns a handle, or an error wrapping
	// ErrLeaseUnavailable when another node holds the conversation.
	AcquireLease(ctx context.Context, key, turnID string) (LeaseHandle, error)
}

// LeaseHandle is a held cluster lease. Implementations must tolerate a
// nil receiver so a caller that has no leaser needs no branch.
type LeaseHandle interface {
	// Heartbeat extends the lease. Returning an error means the lease
	// was lost and the turn should stop.
	Heartbeat(ctx context.Context) error
	Release(ctx context.Context)
}

// mint builds the lease handed to a caller, taking the cluster lease
// on the way. One chokepoint deliberately: a path that returned a
// Lease without it would serialise locally and silently not across
// nodes, which looks identical until two gateways are running.
//
// Failing to take the cluster lease means another node owns this
// conversation, so the local slot is given back and the caller is told
// to drop — except for a continuation, which waits for the peer's turn
// to finish, because an approved action must not be discarded.
func (g *TurnGate) mint(ctx context.Context, key, turnID string, batch, batchTurnIDs []string, superseded int, continuation bool) (*Lease, Disposition) {
	l := &Lease{ctx: ctx, gate: g, key: key, log: g.log, Batch: batch, BatchTurnIDs: batchTurnIDs, Superseded: superseded}
	if g.leaser == nil {
		return l, Admitted
	}

	handle, err := g.leaser.AcquireLease(ctx, key, turnID)
	for continuation && errors.Is(err, ErrLeaseUnavailable) && ctx.Err() == nil {
		// A peer's active turn delays an approved continuation rather than discarding it.
		timer := time.NewTimer(continuationLeaseRetryInterval)
		select {
		case <-timer.C:
		case <-ctx.Done():
		}
		timer.Stop()
		if ctx.Err() != nil {
			g.release(key)
			return nil, Dropped
		}
		handle, err = g.leaser.AcquireLease(ctx, key, turnID)
	}
	if err != nil {
		g.log.Info("gateway: conversation is held by another node",
			"key", key, "err", err)
		g.release(key)
		return nil, Dropped
	}
	l.lost = make(chan struct{})
	l.ctx, l.cancel = context.WithCancelCause(turn.WithLeaseLoss(ctx, l.lost))
	l.cluster = handle
	l.stopBeat = make(chan struct{})
	go l.beat(g.heartbeat)
	return l, Admitted
}

// beat extends the cluster lease until release. A turn that outruns
// the TTL without this is treated as dead by peers, and the
// conversation is taken over while it is still running.
func (l *Lease) beat(every time.Duration) {
	if every <= 0 {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-l.stopBeat:
			return
		case <-t.C:
			// Background context: the turn's context may already be
			// cancelled by a hard timeout while the agent is still
			// unwinding, and dropping the lease at that moment would
			// hand the conversation to a peer mid-write.
			if err := l.cluster.Heartbeat(context.WithoutCancel(context.Background())); err != nil {
				cause := fmt.Errorf("%w: %w", ErrLeaseLost, err)
				close(l.lost)
				l.cancel(cause)
				l.log.Warn("gateway: lost the cluster lease mid-turn",
					"key", l.key, "err", cause)
				return
			}
		}
	}
}
