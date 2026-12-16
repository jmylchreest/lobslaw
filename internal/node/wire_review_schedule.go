package node

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/internal/github/readiness"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/scheduler"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// Schedule write bounds and the view's state names.
const (
	reviewScheduleRetries      = 3
	reviewScheduleRetryBackoff = 50 * time.Millisecond
	reviewScheduleApplyTimeout = 5 * time.Second
	reviewScheduleReadPoll     = 25 * time.Millisecond

	scheduleStateScheduled = "scheduled"
	scheduleStatePaused    = "paused"
	scheduleStateMissing   = "missing"

	reviewScheduleNamePrefix = "Native review discovery "
)

var errReviewScheduleForeign = fmt.Errorf("%w: a schedule with this identity belongs to something else", console.ErrForbidden)

// reviewScheduleStore owns the one discovery schedule of each responsibility; every write is a revision-checked claim.
type reviewScheduleStore struct {
	store *memory.Store
	apply func(context.Context, []byte, time.Duration) (any, error)
	now   func() time.Time
}

func (s reviewScheduleStore) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// get returns the schedule at the responsibility's identity, nil when absent, and refuses one it does not own.
func (s reviewScheduleStore) get(owner, botID, id string) (*pb.ScheduledTaskRecord, error) {
	raw, err := s.store.Get(memory.BucketScheduledTasks, readiness.DiscoveryScheduleID(id))
	if err != nil {
		if memory.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	var rec pb.ScheduledTaskRecord
	if err = proto.Unmarshal(raw, &rec); err != nil {
		return nil, fmt.Errorf("decode review schedule: %w", err)
	}
	if rec.Owner != "bot:"+botID || rec.HandlerRef != readiness.DiscoveryHandlerRef || rec.Params[readiness.ParamRequestedBy] != owner || rec.Params[readiness.ParamResponsibility] != id {
		return nil, errReviewScheduleForeign
	}
	return &rec, nil
}

// CheckSchedule validates what a write would store, so it can run before the responsibility is saved.
func (s reviewScheduleStore) CheckSchedule(spec console.ReviewScheduleSpec) error {
	if spec.Cadence != "" {
		if _, err := scheduler.ParseAgentSchedule(spec.Cadence); err != nil {
			return fmt.Errorf("%w: %w", console.ErrInvalid, err)
		}
	}
	if spec.Rules != nil {
		if _, err := readiness.CheckRulesPaths(spec.Rules); err != nil {
			return fmt.Errorf("%w: rules_paths: %w", console.ErrInvalid, err)
		}
	}
	return nil
}

// desired is the schedule a responsibility calls for; unset spec fields keep what the current record holds.
func (s reviewScheduleStore) desired(cur *pb.ScheduledTaskRecord, rec *pb.ReviewResponsibility, spec console.ReviewScheduleSpec) (*pb.ScheduledTaskRecord, error) {
	next := &pb.ScheduledTaskRecord{Id: readiness.DiscoveryScheduleID(rec.Id), CreatedAt: timestamppb.New(s.clock())}
	if cur != nil {
		next = proto.Clone(cur).(*pb.ScheduledTaskRecord)
	}
	if next.Params == nil {
		next.Params = map[string]string{}
	}
	cadence := cmp.Or(spec.Cadence, next.Schedule)
	rules := next.Params[readiness.ParamRules]
	if spec.Rules != nil {
		paths, err := readiness.CheckRulesPaths(spec.Rules)
		if err != nil {
			return nil, fmt.Errorf("%w: rules_paths: %w", console.ErrInvalid, err)
		}
		encoded, err := json.Marshal(paths)
		if err != nil {
			return nil, err
		}
		rules = string(encoded)
	}
	if cadence == "" || rules == "" {
		return nil, fmt.Errorf("%w: the schedule is missing, so a cadence and rules_paths are required to restore it", console.ErrInvalid)
	}
	parsed, err := scheduler.ParseAgentSchedule(cadence)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", console.ErrInvalid, err)
	}
	next.Name = reviewScheduleNamePrefix + rec.Id
	next.Owner = "bot:" + rec.BotId
	next.HandlerRef = readiness.DiscoveryHandlerRef
	next.Params[readiness.ParamRequestedBy], next.Params[readiness.ParamResponsibility], next.Params[readiness.ParamRules] = rec.Owner, rec.Id, rules
	// DECISION: only a shadow responsibility fires, since the handler refuses active mode and a paused task cannot log refusals forever.
	enabled := rec.Mode == pb.ReviewMode_REVIEW_MODE_SHADOW
	if enabled && (cur == nil || !cur.Enabled || cur.Schedule != cadence) {
		next.NextRun = timestamppb.New(parsed.Next(s.clock()))
	}
	next.Schedule, next.Enabled = cadence, enabled
	return next, nil
}

// ReconcileSchedule creates the schedule when absent and otherwise edits it, and does nothing when it already matches.
func (s reviewScheduleStore) ReconcileSchedule(ctx context.Context, rec *pb.ReviewResponsibility, spec console.ReviewScheduleSpec) error {
	if s.apply == nil {
		return console.ErrUnavailable
	}
	for attempt := range reviewScheduleRetries {
		cur, err := s.get(rec.Owner, rec.BotId, rec.Id)
		if err != nil {
			return err
		}
		next, err := s.desired(cur, rec, spec)
		if err != nil {
			return err
		}
		if cur != nil && proto.Equal(cur, next) {
			return nil
		}
		var revision uint64
		var claimer string
		if cur != nil {
			revision, claimer = cur.Revision, cur.ClaimedBy
		}
		err = s.claim(ctx, next, revision, claimer)
		if err == nil {
			s.awaitLocal(ctx, next.Id, func(got *pb.ScheduledTaskRecord) bool { return sameSchedule(got, next) })
		}
		if !errors.Is(err, memory.ErrClaimConflict) {
			return err
		}
		if attempt < reviewScheduleRetries-1 {
			if err = sleepContext(ctx, reviewScheduleRetryBackoff); err != nil {
				return err
			}
		}
	}
	return console.ErrConflict
}

// claim writes with expected revision zero to create only when absent, or at the revision read, so no concurrent write is lost.
func (s reviewScheduleStore) claim(ctx context.Context, rec *pb.ScheduledTaskRecord, revision uint64, claimer string) error {
	entry := &pb.LogEntry{Op: pb.LogOp_LOG_OP_CLAIM, Id: rec.Id, ExpectedRevision: &revision, ExpectedClaimer: claimer, Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: rec}}
	return s.propose(ctx, entry)
}

func (s reviewScheduleStore) propose(ctx context.Context, entry *pb.LogEntry) error {
	data, err := proto.Marshal(entry)
	if err != nil {
		return err
	}
	resp, err := s.apply(ctx, data, reviewScheduleApplyTimeout)
	if err == nil {
		err, _ = resp.(error)
	}
	return err
}

// RemoveSchedule deletes the schedule if there is one; absent is success.
func (s reviewScheduleStore) RemoveSchedule(ctx context.Context, owner, botID, id string) error {
	if s.apply == nil {
		return console.ErrUnavailable
	}
	cur, err := s.get(owner, botID, id)
	if err != nil || cur == nil {
		return err
	}
	return s.remove(ctx, cur.Id)
}

func (s reviewScheduleStore) remove(ctx context.Context, id string) error {
	err := s.propose(ctx, &pb.LogEntry{Op: pb.LogOp_LOG_OP_DELETE, Id: id, Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: &pb.ScheduledTaskRecord{Id: id}}})
	if err == nil {
		s.awaitLocal(ctx, id, func(got *pb.ScheduledTaskRecord) bool { return got == nil })
	}
	return err
}

// sameSchedule compares what a write sets, ignoring the revision and claim the FSM and scheduler own.
func sameSchedule(got, want *pb.ScheduledTaskRecord) bool {
	return got != nil && got.Schedule == want.Schedule && got.Enabled == want.Enabled && got.Owner == want.Owner && maps.Equal(got.Params, want.Params) && got.HandlerRef == want.HandlerRef
}

// awaitLocal waits briefly for a forwarded write to reach this node's store, so the next read does not show stale state.
func (s reviewScheduleStore) awaitLocal(ctx context.Context, id string, done func(*pb.ScheduledTaskRecord) bool) {
	deadline := time.Now().Add(reviewScheduleApplyTimeout)
	for {
		var got *pb.ScheduledTaskRecord
		if raw, err := s.store.Get(memory.BucketScheduledTasks, id); err == nil {
			got = &pb.ScheduledTaskRecord{}
			if proto.Unmarshal(raw, got) != nil {
				got = nil
			}
		}
		if done(got) || time.Now().After(deadline) || sleepContext(ctx, reviewScheduleReadPoll) != nil {
			return
		}
	}
}

// ReviewSchedule describes the stored schedule, or says it is missing.
func (s reviewScheduleStore) ReviewSchedule(_ context.Context, owner, botID, id string) (console.ReviewScheduleView, error) {
	cur, err := s.get(owner, botID, id)
	if err != nil {
		return console.ReviewScheduleView{}, err
	}
	if cur == nil {
		return console.ReviewScheduleView{State: scheduleStateMissing}, nil
	}
	view := console.ReviewScheduleView{State: scheduleStateScheduled, Cadence: cur.Schedule, LastError: cur.Params["last_error"], LastOutcome: cur.Params["last_dispatch_status"]}
	if !cur.Enabled {
		view.State = scheduleStatePaused
	}
	if err := json.Unmarshal([]byte(cur.Params[readiness.ParamRules]), &view.RulesPaths); err != nil {
		view.RulesPaths = nil
	}
	if cur.Enabled && cur.NextRun != nil {
		view.NextRun = cur.NextRun.AsTime().UTC().Format(time.RFC3339)
	}
	if cur.LastRun != nil {
		view.LastRun = cur.LastRun.AsTime().UTC().Format(time.RFC3339)
	}
	return view, nil
}

// sleepContext waits for d or the context, whichever ends first.
func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

var _ console.ReviewSchedules = reviewScheduleStore{}

func (n *Node) reviewSchedules() reviewScheduleStore {
	s := reviewScheduleStore{store: n.store}
	if n.raft != nil {
		s.apply = n.raft.ApplyOrForward
	}
	return s
}
