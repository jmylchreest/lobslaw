// Package watch runs agent:watch commitments: checks that re-arm themselves and speak only on change.
package watch

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/promptguard"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// HandlerRef is the commitment handler every watch points at.
const HandlerRef = "agent:watch"

// ReportTool is the builtin a probe turn must end by calling.
const ReportTool = "watch_report"

// Commitment param keys; channel and chat id match commitment_create's so a probe is an ordinary commitment turn.
const (
	ParamPrompt      = "prompt"
	ParamChannel     = "channel"
	ParamChatID      = "chat_id"
	ParamInterval    = "interval"
	ParamExpiresAt   = "expires_at"
	ParamMaxFailures = "max_failures"
)

// Bounds on what the model may ask for: every probe is a full agent turn.
const (
	DefaultInterval     time.Duration = time.Hour
	MinInterval         time.Duration = 5 * time.Minute
	MaxInterval         time.Duration = 24 * time.Hour
	DefaultLifetime     time.Duration = 7 * 24 * time.Hour
	MaxLifetime         time.Duration = 90 * 24 * time.Hour
	DefaultMaxFailures  uint32        = 5
	MaxFailuresLimit    uint32        = 20
	BackoffFactor       float64       = 1.5
	MaxObservationBytes int           = 256
	MaxSummaryBytes     int           = 1024
	// StopRetryDelay and MaxStopAttempts bound how long an undelivered stop message keeps the watch alive.
	StopRetryDelay  time.Duration = 15 * time.Minute
	MaxStopAttempts uint32        = 8
	// DormantRecheckDelay is how often a watch waiting for data contract 4 looks again.
	DormantRecheckDelay time.Duration = 15 * time.Minute
)

// ErrDormant is a watch operation before the cluster has activated the data contract that stores watch state.
var ErrDormant = errors.New("watches need the cluster on data contract 4; finish the upgrade first")

// ErrUnreachable is a watch whose owner nothing could tell, refused before any check is paid for.
var ErrUnreachable = errors.New("a watch could never tell you anything from here; bind a notification channel, or ask from a chat that can be messaged later")

// Why a watch stopped, recorded on WatchState.stopped_reason.
const (
	StoppedExpired   = "expired"
	StoppedSuspended = "suspended"
	StoppedInvalid   = "invalid"
)

// ErrNoReport is a probe that never called watch_report: a failure, never an unchanged result.
var ErrNoReport = errors.New("the check ended without calling " + ReportTool)

// Report is what a probe turn said through watch_report.
type Report struct {
	// State is the canonical fact; it alone decides whether anything changed.
	State string
	// Summary is the human sentence sent when it did.
	Summary string
}

// NewReport validates a watch_report call; state is replayed into later prompts, so it is bounded and scanned.
func NewReport(state, summary string) (Report, error) {
	state = strings.Join(strings.Fields(state), " ")
	summary = strings.TrimSpace(summary)
	switch {
	case state == "":
		return Report{}, errors.New("state is required")
	case len(state) > MaxObservationBytes:
		return Report{}, fmt.Errorf("state is %d bytes; report one short canonical fact of at most %d", len(state), MaxObservationBytes)
	case len(summary) > MaxSummaryBytes:
		return Report{}, fmt.Errorf("summary is %d bytes; keep it under %d", len(summary), MaxSummaryBytes)
	}
	if f, bad := promptguard.Suspicious(state); bad {
		return Report{}, fmt.Errorf("state refused (%s); report only the observed fact", f)
	}
	if summary == "" {
		summary = state
	}
	return Report{State: state, Summary: summary}, nil
}

func (r Report) digest() string {
	sum := sha256.Sum256([]byte(r.State))
	return hex.EncodeToString(sum[:])
}

// Spec is what a watch was asked to do, inside the bounds above.
type Spec struct {
	Interval    time.Duration
	ExpiresAt   time.Time
	MaxFailures uint32
}

// NewSpec clamps a request, zero values taking defaults, and refuses one that ends within an interval.
func NewSpec(interval time.Duration, expiresAt time.Time, maxFailures uint32, now time.Time) (Spec, error) {
	s := Spec{Interval: interval, ExpiresAt: expiresAt, MaxFailures: maxFailures}.clamped(now)
	if s.ExpiresAt.Before(now.Add(s.Interval)) {
		return Spec{}, fmt.Errorf("it would end before its second check (interval %s); use a one-shot commitment instead", s.Interval)
	}
	return s, nil
}

func (s Spec) clamped(now time.Time) Spec {
	if s.Interval <= 0 {
		s.Interval = DefaultInterval
	}
	s.Interval = min(max(s.Interval, MinInterval), MaxInterval)
	if s.ExpiresAt.IsZero() {
		s.ExpiresAt = now.Add(DefaultLifetime)
	}
	if latest := now.Add(MaxLifetime); s.ExpiresAt.After(latest) {
		s.ExpiresAt = latest
	}
	if s.MaxFailures == 0 {
		s.MaxFailures = DefaultMaxFailures
	}
	s.MaxFailures = min(s.MaxFailures, MaxFailuresLimit)
	return s
}

// SetParams writes the spec into commitment params.
func (s Spec) SetParams(p map[string]string) {
	p[ParamInterval] = s.Interval.String()
	p[ParamExpiresAt] = s.ExpiresAt.UTC().Format(time.RFC3339)
	p[ParamMaxFailures] = strconv.FormatUint(uint64(s.MaxFailures), 10)
}

// specFromParams clamps again: anything that can PUT a commitment can write params.
func specFromParams(p map[string]string, now time.Time) (Spec, error) {
	interval, err := time.ParseDuration(p[ParamInterval])
	if err != nil {
		return Spec{}, fmt.Errorf("interval: %w", err)
	}
	expires, err := time.Parse(time.RFC3339, p[ParamExpiresAt])
	if err != nil {
		return Spec{}, fmt.Errorf("expiry: %w", err)
	}
	failures, err := strconv.ParseUint(p[ParamMaxFailures], 10, 32)
	if err != nil {
		return Spec{}, fmt.Errorf("max failures: %w", err)
	}
	return Spec{Interval: interval, ExpiresAt: expires, MaxFailures: uint32(failures)}.clamped(now), nil
}

func (s Spec) state() *lobslawv1.WatchState {
	return &lobslawv1.WatchState{
		Interval:     durationpb.New(s.Interval),
		BaseInterval: durationpb.New(s.Interval),
		ExpiresAt:    timestamppb.New(s.ExpiresAt),
		MaxFailures:  s.MaxFailures,
	}
}

// Backoff is base × BackoffFactor^steps within the interval bounds, whatever state it is handed.
func Backoff(base time.Duration, steps uint32) time.Duration {
	d := max(base, MinInterval)
	for range steps {
		if d >= MaxInterval {
			break
		}
		d = time.Duration(float64(d) * BackoffFactor)
	}
	return min(d, MaxInterval)
}

// probeTools is all a check may call: nothing private, nothing that writes or speaks.
var probeTools = []string{ReportTool, "fetch_url", "web_search", "current_time"}

// ProbeTools returns the allow-list, for checks that the offered list matches it.
func ProbeTools() []string { return slices.Clone(probeTools) }

// ProbeAllows refuses a nil def (skill or unknown) and declared Effects (private state fetch_url could carry out).
func ProbeAllows(name string, def *types.ToolDef) bool {
	if name == ReportTool {
		return true
	}
	return def != nil && def.Effects == nil && slices.Contains(probeTools, name)
}
