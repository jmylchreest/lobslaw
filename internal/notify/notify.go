package notify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// DefaultTTL is the expiry window applied to notifications that
// don't carry an explicit ExpiresAt. Picked at 5 minutes per the
// design constraint: stale commitment-fire messages shouldn't
// reach the user hours after the bot recovered from an outage.
const DefaultTTL = 5 * time.Minute

// Urgency tags affect default TTL and may later affect routing
// (which sinks get the message in priority order). Today they're
// metadata only — the broadcast strategy delivers to all sinks
// regardless of urgency.
type Urgency string

const (
	UrgencyLow    Urgency = "low"
	UrgencyNormal Urgency = "normal"
	UrgencyHigh   Urgency = "high"
)

// Notification is one outbound message to a user. The payload is
// channel-agnostic plaintext; sinks render it however their
// channel demands.
type Notification struct {
	// RequireAll reports partial broadcasts to callers that retain a visible delivery outcome.
	RequireAll bool
	// SkipChannels have already been accepted by a durable transport outbox.
	SkipChannels      []string
	BotID             string
	UserID            string
	Body              string
	Urgency           Urgency
	ExpiresAt         time.Time
	OriginatorChannel string
	OriginatorID      string
	Reason            string
	// FallbackToBound sends an inbound-only originator's notification to the user's bound channels instead.
	// Only a system-owned recipient may set it: a model-chosen user_id with it set could ring anyone's devices.
	FallbackToBound bool
}

// Sink is one channel's delivery adapter. Each gateway channel
// (telegram, REST, future Slack/Matrix) registers a Sink at boot.
type Sink interface {
	ChannelType() string
	Deliver(ctx context.Context, address, body string) error
}

// InboundOnly is a sink that can never dial out later, such as REST without a callback; broadcasts skip it,
// and a FallbackToBound notification from it goes to the user's bound channels.
type InboundOnly interface {
	InboundOnly() bool
}

func dialsOut(s Sink) bool {
	in, ok := s.(InboundOnly)
	return !ok || !in.InboundOnly()
}

// PrefsLookup is the subset of memory.UserPrefsService the notify
// service needs. Interface so tests can substitute a fake.
type PrefsLookup interface {
	Get(ctx context.Context, userID string) (*lobslawv1.UserPreferences, error)
}

// Service dispatches Notifications across registered Sinks. One
// Service per node; multi-node clusters each run their own and
// the agent calls into whichever is local.
type Service struct {
	prefs  PrefsLookup
	logger *slog.Logger

	mu    sync.RWMutex
	sinks map[string]Sink
}

// NewService constructs a Service. prefs may be nil for test setups
// that pre-populate addresses out-of-band; production wires the
// memory.UserPrefsService here.
func NewService(prefs PrefsLookup, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		prefs:  prefs,
		logger: logger,
		sinks:  make(map[string]Sink),
	}
}

// RegisterSink installs a sink. Per channel type — registering a
// second sink for the same type replaces the first (the gateway
// channel layer guarantees one handler per channel anyway). Fails
// on empty ChannelType so a misconfigured handler crashes loudly
// at boot rather than silently dropping notifications.
func (s *Service) RegisterSink(sink Sink) error {
	if sink == nil {
		return errors.New("notify: nil sink")
	}
	t := strings.TrimSpace(sink.ChannelType())
	if t == "" {
		return errors.New("notify: sink has empty ChannelType")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sinks[t] = sink
	return nil
}

// ErrExpired surfaces when a notification's ExpiresAt is in the
// past at the moment Send is called. Callers can branch on this
// for retry vs. drop logic.
var ErrExpired = errors.New("notify: notification expired before delivery")

// ErrUserUnbound means routing found no channel to try: no bound address
// for any registered sink and no outbound-capable originator. A missing
// prefs row alone is not unbound. Different from delivery failure.
var ErrUserUnbound = errors.New("notify: user has no reachable channel addresses")

// ErrExternalUndelivered means the Hob inbox has the notification but no external channel took it.
var ErrExternalUndelivered = errors.New("notify: stored in the Hob inbox but no external channel accepted it")

// ErrUndelivered means no sink took the message; logs keep only a failure category and HTTP status.
var ErrUndelivered = errors.New("notify: no channel accepted the message")

// ErrPartlyUndelivered means some bound channels accepted a broadcast and others failed.
var ErrPartlyUndelivered = errors.New("notify: some channels did not accept the message")

// StatusError reports a sink's HTTP status without its address.
type StatusError struct{ Code int }

func (e *StatusError) Error() string { return fmt.Sprintf("sink answered HTTP %d", e.Code) }

// Only these fixed categories are logged, because sink errors can quote private URLs.
func failureKind(err error) (kind string, status int) {
	var statusErr *StatusError
	var netErr net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout", 0
	case errors.Is(err, context.Canceled):
		return "canceled", 0
	case errors.As(err, &netErr) && netErr.Timeout():
		return "timeout", 0
	case errors.As(err, &statusErr):
		return "http_status", statusErr.Code
	default:
		return "failed", 0
	}
}

// Send dispatches n. Behaviour:
//
//   - Expired ⇒ return ErrExpired without touching any sink.
//   - OriginatorChannel set ⇒ deliver only on that channel using
//     the user's bound address for that channel type.
//   - OriginatorChannel empty ⇒ broadcast: deliver on every
//     channel-address pair the user has bound that has a
//     registered sink.
//
// Per-sink failures are logged and continue (one bad channel
// shouldn't block the rest). Returns nil iff at least one sink
// successfully delivered, OR ErrUserUnbound when no sink could
// be matched, OR ErrExpired, OR ErrUndelivered when no sink
// accepted the message.
// RequireAll also reports a partial broadcast failure to callers that record the outcome.
func (s *Service) Send(ctx context.Context, n Notification) error {
	if strings.TrimSpace(n.UserID) == "" {
		return errors.New("notify: user_id required")
	}
	if strings.TrimSpace(n.Body) == "" {
		return errors.New("notify: body required")
	}
	if n.ExpiresAt.IsZero() {
		n.ExpiresAt = time.Now().Add(DefaultTTL)
	}
	if time.Now().After(n.ExpiresAt) {
		s.logger.Warn("notify: dropping expired notification",
			"user", n.UserID, "expires_at", n.ExpiresAt, "reason", n.Reason)
		return ErrExpired
	}

	targets, reply, err := s.targets(ctx, n)
	if err != nil {
		return err
	}
	if reply {
		// The user is expecting a reply on this exact channel, so its failure is the result.
		if err := targets[0].sink.Deliver(ctx, targets[0].address, n.Body); err != nil {
			kind, status := failureKind(err)
			attrs := []any{"user", n.UserID, "channel", targets[0].channel, "failure", kind}
			if status != 0 {
				attrs = append(attrs, "status", status)
			}
			s.logger.Warn("notify: sink delivery failed", attrs...)
			return ErrUndelivered
		}
		return nil
	}
	return s.broadcast(ctx, n, targets)
}

// Reachable reports whether Send could route n anywhere, without delivering it; nil means a sink and address exist.
func (s *Service) Reachable(ctx context.Context, n Notification) error {
	if strings.TrimSpace(n.UserID) == "" {
		return errors.New("notify: user_id required")
	}
	_, _, err := s.targets(ctx, n)
	return err
}

// target is one sink and the address Send would hand it.
type target struct {
	sink    Sink
	channel string
	address string
}

// targets is Send's routing, shared with Reachable so a check cannot drift from delivery; reply marks the originator path.
func (s *Service) targets(ctx context.Context, n Notification) (targets []target, reply bool, err error) {
	prefs, err := s.lookupPrefs(ctx, n.UserID)
	if err != nil {
		return nil, false, err
	}
	if sink := s.sinkFor(n.OriginatorChannel); n.OriginatorChannel != "" && (!n.FallbackToBound || (sink != nil && dialsOut(sink))) {
		targets, err = s.originatorTarget(n, prefs)
		return targets, true, err
	}
	targets, err = s.broadcastTargets(n, prefs)
	return targets, false, err
}

func (s *Service) lookupPrefs(ctx context.Context, userID string) (*lobslawv1.UserPreferences, error) {
	if s.prefs == nil {
		return nil, errors.New("notify: prefs lookup not wired")
	}
	prefs, err := s.prefs.Get(ctx, userID)
	if err != nil {
		// A missing row is empty preferences; routing decides whether any channel is reachable.
		if errors.Is(err, types.ErrNotFound) {
			return &lobslawv1.UserPreferences{UserId: userID}, nil
		}
		return nil, fmt.Errorf("notify: lookup prefs for %s: %w", userID, err)
	}
	return prefs, nil
}

// originatorTarget handles the inbound-reply path: only the
// originating channel, using the address bound for that channel type.
func (s *Service) originatorTarget(n Notification, prefs *lobslawv1.UserPreferences) ([]target, error) {
	if slices.Contains(n.SkipChannels, n.OriginatorChannel) {
		return nil, ErrUserUnbound
	}
	addr := findChannelAddress(prefs, n.OriginatorChannel)
	if addr == "" {
		// Originator delivery falls back to OriginatorID — the
		// channel-level identifier from the inbound message.
		// This handles the case where prefs hasn't been
		// populated yet but we still have a live channel context.
		addr = n.OriginatorID
	}
	if addr == "" {
		return nil, fmt.Errorf("%w (originator channel %q has no bound address)",
			ErrUserUnbound, n.OriginatorChannel)
	}
	sink := s.sinkFor(n.OriginatorChannel)
	if sink == nil || !dialsOut(sink) {
		// A channel with no outbound sink is nowhere to send, just like a missing binding.
		return nil, fmt.Errorf("%w (no outbound sink for channel %q)", ErrUserUnbound, n.OriginatorChannel)
	}
	return []target{{sink: sink, channel: n.OriginatorChannel, address: addr}}, nil
}

// broadcastTargets handles the self-generated path: every
// (channel, address) pair in prefs that has a registered sink.
// Returns ErrUserUnbound iff no sinks matched any of the user's bindings.
func (s *Service) broadcastTargets(n Notification, prefs *lobslawv1.UserPreferences) ([]target, error) {
	if prefs == nil {
		return nil, ErrUserUnbound
	}
	var targets []target
	for _, c := range prefs.Channels {
		if slices.Contains(n.SkipChannels, c.Type) {
			continue
		}
		sink := s.sinkFor(c.Type)
		if sink == nil || !dialsOut(sink) {
			s.logger.Debug("notify: no sink for channel type; skipping",
				"user", n.UserID, "channel", c.Type)
			continue
		}
		targets = append(targets, target{sink: sink, channel: c.Type, address: c.Address})
	}
	if len(targets) == 0 {
		return nil, ErrUserUnbound
	}
	return targets, nil
}

// broadcast continues past per-sink errors — partial delivery is
// better than zero delivery — and returns ErrUndelivered when none took it.
func (s *Service) broadcast(ctx context.Context, n Notification, targets []target) error {
	delivered := 0
	for _, t := range targets {
		if err := t.sink.Deliver(ctx, t.address, n.Body); err != nil {
			kind, status := failureKind(err)
			attrs := []any{"user", n.UserID, "channel", t.channel, "failure", kind}
			if status != 0 {
				attrs = append(attrs, "status", status)
			}
			s.logger.Warn("notify: sink delivery failed", attrs...)
			continue
		}
		delivered++
	}
	if delivered == 0 {
		return ErrUndelivered
	}
	if n.RequireAll && delivered != len(targets) {
		return ErrPartlyUndelivered
	}
	return nil
}

func (s *Service) sinkFor(channelType string) Sink {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sinks[channelType]
}

// findChannelAddress returns the prefs address bound for the given
// channel type, or "" when not found.
func findChannelAddress(prefs *lobslawv1.UserPreferences, channelType string) string {
	if prefs == nil {
		return ""
	}
	for _, c := range prefs.Channels {
		if c.Type == channelType {
			return c.Address
		}
	}
	return ""
}
