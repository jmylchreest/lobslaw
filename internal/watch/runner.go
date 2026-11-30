package watch

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/promptguard"
	"github.com/jmylchreest/lobslaw/internal/scheduler"
	"github.com/jmylchreest/lobslaw/pkg/promptgen"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

const (
	// observationSource labels the replayed observation's untrusted block.
	observationSource = "watch:last-observation"
	// maxReasonBytes caps the failure text quoted to the owner.
	maxReasonBytes = 200
)

// ProbeFunc runs one check turn and returns what it reported.
type ProbeFunc func(ctx context.Context, c *lobslawv1.AgentCommitment, prompt string) (Report, error)

// NotifyFunc tells a watch's owner something, failing when nothing was delivered.
type NotifyFunc func(ctx context.Context, c *lobslawv1.AgentCommitment, body string) error

// Runner is the agent:watch commitment handler.
type Runner struct {
	Probe  ProbeFunc
	Notify NotifyFunc
	// Active reports whether watch state may be written; nil fails closed.
	Active func() bool
	Log    *slog.Logger
}

// Handle runs one check; registered Idempotent, the scheduler persists c.Watch under the claim's revision CAS.
func (r Runner) Handle(ctx context.Context, c *lobslawv1.AgentCommitment) error {
	now := time.Now()
	// Below the contract nothing may write c.Watch, so the watch waits untouched.
	if r.Active == nil || !r.Active() {
		r.log().Warn("watch: waiting for data contract 4", "id", c.Id)
		return &scheduler.RetryAfter{At: now.Add(DormantRecheckDelay), Reason: ErrDormant.Error()}
	}
	if c.GetWatch().GetBaseInterval() == nil {
		spec, err := specFromParams(c.Params, now)
		if err != nil {
			if c.Watch == nil {
				c.Watch = &lobslawv1.WatchState{}
			}
			return r.stop(ctx, c, now, StoppedInvalid,
				fmt.Sprintf("I couldn't start watching %s: its settings are unreadable (%s).", subject(c), failureReason(err)))
		}
		c.Watch = spec.state()
	}
	st := c.Watch
	expires := st.GetExpiresAt().AsTime()
	switch {
	case st.FailedRuns >= st.MaxFailures:
		return r.stop(ctx, c, now, StoppedSuspended, suspensionMessage(c))
	case !now.Before(expires):
		return r.stop(ctx, c, now, StoppedExpired, expiryMessage(c, now))
	}

	report, err := r.Probe(ctx, c, Prompt(c))
	if err == nil {
		err = r.record(ctx, c, report, now)
	}
	// A shutdown is not the check's fault, nor its message's; try again as soon as a node can.
	if err != nil && ctx.Err() != nil {
		return interrupted(now)
	}
	st.LastChecked = timestamppb.New(now)
	if err != nil {
		st.FailedRuns++
		st.LastFailure = failureReason(err)
		r.log().Warn("watch: check failed", "id", c.Id, "failed_runs", st.FailedRuns, "err", err)
		if st.FailedRuns >= st.MaxFailures {
			return r.stop(ctx, c, now, StoppedSuspended, suspensionMessage(c))
		}
	}

	interval := Backoff(st.GetBaseInterval().AsDuration(), st.UnchangedRuns+st.FailedRuns)
	st.Interval = durationpb.New(interval)
	next := now.Add(interval)
	if next.After(expires) {
		next = expires
	}
	return &scheduler.RetryAfter{At: next, Reason: "next watch check"}
}

// record accepts a report; a change is kept only once its owner has been told, so an undelivered one is seen again.
func (r Runner) record(ctx context.Context, c *lobslawv1.AgentCommitment, report Report, now time.Time) error {
	st := c.Watch
	digest := report.digest()
	if digest == st.Digest {
		st.FailedRuns = 0
		st.UnchangedRuns++
		return nil
	}
	if err := r.Notify(ctx, c, changeMessage(c, report, st.Digest == "")); err != nil {
		return fmt.Errorf("the change could not be delivered: %w", err)
	}
	st.Digest, st.Observation = digest, report.State
	st.LastChanged = timestamppb.New(now)
	st.FailedRuns, st.UnchangedRuns = 0, 0
	st.LastFailure = ""
	return nil
}

// stop ends the watch out loud: a silent end leaves the owner believing it still runs, so delivery is retried first.
func (r Runner) stop(ctx context.Context, c *lobslawv1.AgentCommitment, now time.Time, reason, body string) error {
	st := c.Watch
	if err := r.Notify(ctx, c, body); err != nil {
		if ctx.Err() != nil {
			return interrupted(now)
		}
		st.StopAttempts++
		if st.StopAttempts < MaxStopAttempts {
			r.log().Warn("watch: stop message undelivered; retrying", "id", c.Id, "attempt", st.StopAttempts, "err", err)
			return &scheduler.RetryAfter{At: now.Add(StopRetryDelay), Reason: "stop message undelivered"}
		}
		r.log().Error("watch: stopping without telling the owner", "id", c.Id, "reason", reason, "err", err)
	}
	st.StoppedReason = reason
	r.log().Info("watch: stopped", "id", c.Id, "reason", reason)
	return nil
}

// interrupted re-arms a check a shutdown cut short, leaving every counter as it was.
func interrupted(now time.Time) error {
	return &scheduler.RetryAfter{At: now, Reason: "watch check interrupted"}
}

func (r Runner) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

// Prompt is the probe's message; the last observation is replayed verbatim, as untrusted data the model wrote.
func Prompt(c *lobslawv1.AgentCommitment) string {
	var b strings.Builder
	fmt.Fprintf(&b, "This is a scheduled check for a watch on %s. Do the check below, then call %s once with the current state. "+
		"Do not message anyone: the system compares your state with the last one and tells the user only if it changed.\n\nCheck: %s",
		subject(c), ReportTool, c.Params[ParamPrompt])
	if obs := c.GetWatch().GetObservation(); obs != "" {
		b.WriteString("\n\nLast time you reported the state below. Report in exactly the same shape and wording, changing only what has actually changed.\n")
		b.WriteString(promptgen.WrapContext([]promptgen.ContextBlock{{Source: observationSource, Trust: promptgen.TrustUntrusted, Content: obs}}))
	}
	return b.String()
}

func subject(c *lobslawv1.AgentCommitment) string {
	if c.Reason != "" {
		return c.Reason
	}
	return "your watch " + c.Id
}

func changeMessage(c *lobslawv1.AgentCommitment, r Report, first bool) string {
	if first {
		return fmt.Sprintf("Now watching %s: %s", subject(c), r.Summary)
	}
	return fmt.Sprintf("Update on %s: %s", subject(c), r.Summary)
}

func suspensionMessage(c *lobslawv1.AgentCommitment) string {
	return fmt.Sprintf("I've stopped watching %s: the last %d checks failed (%s).", subject(c), c.Watch.FailedRuns, c.Watch.LastFailure)
}

func expiryMessage(c *lobslawv1.AgentCommitment, now time.Time) string {
	st := c.Watch
	if st.GetLastChanged() == nil {
		return fmt.Sprintf("I've stopped watching %s: it expired, and no check ever reported a value.", subject(c))
	}
	return fmt.Sprintf("I've stopped watching %s: it expired. It hadn't changed in %s (last: %s).",
		subject(c), humanDuration(now.Sub(st.LastChanged.AsTime())), st.Observation)
}

// failureReason makes an error fit to send: provider errors can echo credentials.
func failureReason(err error) string {
	s := promptguard.Redact(err.Error())
	if len(s) <= maxReasonBytes {
		return s
	}
	return strings.ToValidUTF8(s[:maxReasonBytes], "") + "…"
}

func humanDuration(d time.Duration) string {
	const day = 24 * time.Hour
	switch {
	case d >= day:
		return plural(int(d/day), "day")
	case d >= time.Hour:
		return plural(int(d/time.Hour), "hour")
	default:
		return plural(int(d/time.Minute), "minute")
	}
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}
