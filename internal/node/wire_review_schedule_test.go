package node

import (
	"context"
	"encoding/json/v2"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/internal/github/readiness"
	"github.com/jmylchreest/lobslaw/internal/memory"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

var scheduleTestNow = time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)

const (
	scheduleTestOwner = "user:alice"
	scheduleTestBot   = "flint"
	scheduleTestID    = "rr-abcdefghijklmnopqrstuvwxyz"
)

// fsmSchedules applies every schedule write through the real FSM, so claim and revision rules are the production ones.
func fsmSchedules(t *testing.T) (reviewScheduleStore, *memory.Store, *int) {
	t.Helper()
	store := crossOwnerTestStore(t)
	fsm := memory.NewFSM(store)
	writes := new(int)
	var mu sync.Mutex
	return reviewScheduleStore{store: store, now: func() time.Time { return scheduleTestNow }, apply: func(_ context.Context, data []byte, _ time.Duration) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		*writes++
		return fsm.Apply(&raft.Log{Data: data}), nil
	}}, store, writes
}

func scheduleResponsibility(mode pb.ReviewMode) *pb.ReviewResponsibility {
	return &pb.ReviewResponsibility{Id: scheduleTestID, Owner: scheduleTestOwner, BotId: scheduleTestBot, Mode: mode}
}

func storedSchedule(t *testing.T, store *memory.Store) *pb.ScheduledTaskRecord {
	t.Helper()
	raw, err := store.Get(memory.BucketScheduledTasks, readiness.DiscoveryScheduleID(scheduleTestID))
	if err != nil {
		t.Fatal(err)
	}
	var rec pb.ScheduledTaskRecord
	if err = proto.Unmarshal(raw, &rec); err != nil {
		t.Fatal(err)
	}
	return &rec
}

func TestReviewScheduleStoreCreatesTheBotOwnedTaskIdempotently(t *testing.T) {
	s, store, writes := fsmSchedules(t)
	rec := scheduleResponsibility(pb.ReviewMode_REVIEW_MODE_SHADOW)
	spec := console.ReviewScheduleSpec{Cadence: "@every 15m", Rules: []string{"docs/b.md", "docs/a.md"}}
	if err := s.ReconcileSchedule(t.Context(), rec, spec); err != nil {
		t.Fatal(err)
	}
	got := storedSchedule(t, store)
	var rules []string
	if err := json.Unmarshal([]byte(got.Params[readiness.ParamRules]), &rules); err != nil {
		t.Fatal(err)
	}
	if got.Owner != "bot:flint" || got.HandlerRef != readiness.DiscoveryHandlerRef || !got.Enabled || got.Schedule != "@every 15m" || got.Params[readiness.ParamRequestedBy] != scheduleTestOwner || got.Params[readiness.ParamResponsibility] != scheduleTestID || !slices.Equal(rules, []string{"docs/a.md", "docs/b.md"}) {
		t.Fatalf("task %+v", got)
	}
	if !got.NextRun.AsTime().Equal(scheduleTestNow.Add(15 * time.Minute)) {
		t.Fatalf("first run %v", got.NextRun.AsTime())
	}
	if _, err := reviewDiscoveryInput(got); err != nil {
		t.Fatalf("the handler refuses the task the console wrote: %v", err)
	}
	before := *writes
	if err := s.ReconcileSchedule(t.Context(), rec, spec); err != nil || *writes != before {
		t.Fatalf("an unchanged reconcile wrote: %d writes, %v", *writes-before, err)
	}
	if err := s.ReconcileSchedule(t.Context(), rec, console.ReviewScheduleSpec{}); err != nil || *writes != before {
		t.Fatalf("a reconcile with no spec wrote: %v", err)
	}
}

func TestReviewScheduleStoreUpdateModeAndRemoveKeepStep(t *testing.T) {
	s, store, _ := fsmSchedules(t)
	shadow := scheduleResponsibility(pb.ReviewMode_REVIEW_MODE_SHADOW)
	if err := s.ReconcileSchedule(t.Context(), shadow, console.ReviewScheduleSpec{Cadence: "@every 15m", Rules: []string{"docs/a.md"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReconcileSchedule(t.Context(), shadow, console.ReviewScheduleSpec{Cadence: "@every 1h", Rules: []string{"docs/new.md"}}); err != nil {
		t.Fatal(err)
	}
	got := storedSchedule(t, store)
	if got.Schedule != "@every 1h" || !strings.Contains(got.Params[readiness.ParamRules], "docs/new.md") || got.Revision < 2 || !got.NextRun.AsTime().Equal(scheduleTestNow.Add(time.Hour)) {
		t.Fatalf("update did not land: %+v", got)
	}
	active := scheduleResponsibility(pb.ReviewMode_REVIEW_MODE_ACTIVE)
	if err := s.ReconcileSchedule(t.Context(), active, console.ReviewScheduleSpec{}); err != nil {
		t.Fatal(err)
	}
	if got = storedSchedule(t, store); got.Enabled || got.Schedule != "@every 1h" {
		t.Fatalf("active mode left the task firing or lost its cadence: %+v", got)
	}
	if view, err := s.ReviewSchedule(t.Context(), scheduleTestOwner, scheduleTestBot, scheduleTestID); err != nil || view.State != "paused" || view.NextRun != "" {
		t.Fatalf("paused view %+v %v", view, err)
	}
	if err := s.ReconcileSchedule(t.Context(), shadow, console.ReviewScheduleSpec{}); err != nil {
		t.Fatal(err)
	}
	if got = storedSchedule(t, store); !got.Enabled || got.NextRun == nil {
		t.Fatalf("rollback did not resume it: %+v", got)
	}
	if view, err := s.ReviewSchedule(t.Context(), scheduleTestOwner, scheduleTestBot, scheduleTestID); err != nil || view.State != "scheduled" || len(view.RulesPaths) != 1 {
		t.Fatalf("view %+v %v", view, err)
	}
	if err := s.RemoveSchedule(t.Context(), scheduleTestOwner, scheduleTestBot, scheduleTestID); err != nil {
		t.Fatal(err)
	}
	if view, err := s.ReviewSchedule(t.Context(), scheduleTestOwner, scheduleTestBot, scheduleTestID); err != nil || view.State != "missing" {
		t.Fatalf("after remove %+v %v", view, err)
	}
	if err := s.RemoveSchedule(t.Context(), scheduleTestOwner, scheduleTestBot, scheduleTestID); err != nil {
		t.Fatalf("removing an absent schedule must succeed: %v", err)
	}
}

func TestReviewScheduleStoreRepairNeedsCadenceAndRulesWhenMissing(t *testing.T) {
	s, store, writes := fsmSchedules(t)
	rec := scheduleResponsibility(pb.ReviewMode_REVIEW_MODE_SHADOW)
	if err := s.ReconcileSchedule(t.Context(), rec, console.ReviewScheduleSpec{Cadence: "@every 15m"}); !errors.Is(err, console.ErrInvalid) {
		t.Fatalf("restored without rules: %v", err)
	}
	if err := s.ReconcileSchedule(t.Context(), rec, console.ReviewScheduleSpec{Rules: []string{"docs/a.md"}}); !errors.Is(err, console.ErrInvalid) {
		t.Fatalf("restored without cadence: %v", err)
	}
	if *writes != 0 {
		t.Fatal("a refused repair wrote")
	}
	if err := s.ReconcileSchedule(t.Context(), rec, console.ReviewScheduleSpec{Cadence: "@every 15m", Rules: []string{"docs/a.md"}}); err != nil || storedSchedule(t, store) == nil {
		t.Fatal(err)
	}
}

func TestReviewScheduleStoreRefusesValues(t *testing.T) {
	s, _, writes := fsmSchedules(t)
	for name, spec := range map[string]console.ReviewScheduleSpec{
		"sub-minute cadence": {Cadence: "@every 5s", Rules: []string{"docs/a.md"}},
		"not a cadence":      {Cadence: "whenever", Rules: []string{"docs/a.md"}},
		"traversal rules":    {Cadence: "@every 15m", Rules: []string{"../secret"}},
		"empty rules":        {Cadence: "@every 15m", Rules: []string{}},
		"too many rules":     {Cadence: "@every 15m", Rules: manyRules(readiness.MaxRulesPaths + 1)},
	} {
		if err := s.CheckSchedule(spec); !errors.Is(err, console.ErrInvalid) {
			t.Errorf("%s accepted by the check: %v", name, err)
		}
		if err := s.ReconcileSchedule(t.Context(), scheduleResponsibility(pb.ReviewMode_REVIEW_MODE_SHADOW), spec); !errors.Is(err, console.ErrInvalid) {
			t.Errorf("%s accepted by the write: %v", name, err)
		}
	}
	if *writes != 0 {
		t.Fatal("a refused spec wrote")
	}
}

func manyRules(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "docs/r" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + ".md"
	}
	return out
}

func TestReviewScheduleStoreNeverTouchesAnotherOwnersOrKindOfTask(t *testing.T) {
	s, store, writes := fsmSchedules(t)
	id := readiness.DiscoveryScheduleID(scheduleTestID)
	foreign := func(mutate func(*pb.ScheduledTaskRecord)) {
		t.Helper()
		rec := &pb.ScheduledTaskRecord{Id: id, Owner: "bot:flint", HandlerRef: readiness.DiscoveryHandlerRef, Schedule: "@every 15m", Enabled: true, Params: map[string]string{readiness.ParamRequestedBy: scheduleTestOwner, readiness.ParamResponsibility: scheduleTestID, readiness.ParamRules: `["docs/a.md"]`}}
		mutate(rec)
		raw, _ := proto.Marshal(rec)
		if err := store.Put(memory.BucketScheduledTasks, id, raw); err != nil {
			t.Fatal(err)
		}
	}
	for name, mutate := range map[string]func(*pb.ScheduledTaskRecord){
		"another human":   func(r *pb.ScheduledTaskRecord) { r.Params[readiness.ParamRequestedBy] = "user:mallory" },
		"another bot":     func(r *pb.ScheduledTaskRecord) { r.Owner = "bot:other" },
		"another handler": func(r *pb.ScheduledTaskRecord) { r.HandlerRef = "agent:turn" },
		"another subject": func(r *pb.ScheduledTaskRecord) {
			r.Params[readiness.ParamResponsibility] = "rr-zzzzzzzzzzzzzzzzzzzzzzzzzz"
		},
	} {
		foreign(mutate)
		before := storedSchedule(t, store)
		rec := scheduleResponsibility(pb.ReviewMode_REVIEW_MODE_ACTIVE)
		if err := s.ReconcileSchedule(t.Context(), rec, console.ReviewScheduleSpec{Cadence: "@every 1h"}); !errors.Is(err, console.ErrForbidden) {
			t.Errorf("%s: reconcile %v", name, err)
		}
		if err := s.RemoveSchedule(t.Context(), scheduleTestOwner, scheduleTestBot, scheduleTestID); !errors.Is(err, console.ErrForbidden) {
			t.Errorf("%s: remove %v", name, err)
		}
		if _, err := s.ReviewSchedule(t.Context(), scheduleTestOwner, scheduleTestBot, scheduleTestID); !errors.Is(err, console.ErrForbidden) {
			t.Errorf("%s: view %v", name, err)
		}
		if after := storedSchedule(t, store); !proto.Equal(before, after) {
			t.Errorf("%s: the foreign task was modified", name)
		}
	}
	if *writes != 0 {
		t.Fatalf("a refused request reached the log %d times", *writes)
	}
}

func TestReviewScheduleStoreRetriesARevisionConflictAndNeverClobbersAClaim(t *testing.T) {
	s, store, _ := fsmSchedules(t)
	rec := scheduleResponsibility(pb.ReviewMode_REVIEW_MODE_SHADOW)
	if err := s.ReconcileSchedule(t.Context(), rec, console.ReviewScheduleSpec{Cadence: "@every 15m", Rules: []string{"docs/a.md"}}); err != nil {
		t.Fatal(err)
	}
	// A node claims the task for a firing while the edit is in flight, so the first attempt conflicts.
	claimed := storedSchedule(t, store)
	racing := true
	inner := s.apply
	s.apply = func(ctx context.Context, data []byte, d time.Duration) (any, error) {
		if racing {
			racing = false
			c := proto.Clone(claimed).(*pb.ScheduledTaskRecord)
			c.ClaimedBy, c.ClaimExpiresAt = "node-a", timestamppb.New(scheduleTestNow.Add(time.Minute))
			claim := &pb.LogEntry{Op: pb.LogOp_LOG_OP_CLAIM, Id: c.Id, ExpectedRevision: &claimed.Revision, Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: c}}
			raw, _ := proto.Marshal(claim)
			if _, err := inner(ctx, raw, d); err != nil {
				t.Fatal(err)
			}
		}
		return inner(ctx, data, d)
	}
	if err := s.ReconcileSchedule(t.Context(), rec, console.ReviewScheduleSpec{Cadence: "@every 1h"}); err != nil {
		t.Fatal(err)
	}
	got := storedSchedule(t, store)
	if got.Schedule != "@every 1h" || got.ClaimedBy != "node-a" {
		t.Fatalf("the edit was lost or the running claim was clobbered: %+v", got)
	}
}

func TestReviewDiscoveryScheduleBindsToItsResponsibility(t *testing.T) {
	good := func() *pb.ScheduledTaskRecord {
		return &pb.ScheduledTaskRecord{Id: readiness.DiscoveryScheduleID(scheduleTestID), Owner: "bot:flint", Params: map[string]string{readiness.ParamRequestedBy: scheduleTestOwner, readiness.ParamResponsibility: scheduleTestID, readiness.ParamRules: `["docs/a.md"]`}}
	}
	if rules, err := reviewDiscoveryInput(good()); err != nil || !slices.Equal(rules, []string{"docs/a.md"}) {
		t.Fatalf("%v %v", rules, err)
	}
	for name, mutate := range map[string]func(*pb.ScheduledTaskRecord){
		"user owned":     func(r *pb.ScheduledTaskRecord) { r.Owner = "user:alice" },
		"empty bot":      func(r *pb.ScheduledTaskRecord) { r.Owner = "bot:" },
		"no requester":   func(r *pb.ScheduledTaskRecord) { delete(r.Params, readiness.ParamRequestedBy) },
		"bare requester": func(r *pb.ScheduledTaskRecord) { r.Params[readiness.ParamRequestedBy] = "user:" },
		"no subject":     func(r *pb.ScheduledTaskRecord) { delete(r.Params, readiness.ParamResponsibility) },
		"borrowed id":    func(r *pb.ScheduledTaskRecord) { r.Id = readiness.DiscoveryScheduleID("rr-someoneelse") },
		"no rules":       func(r *pb.ScheduledTaskRecord) { r.Params[readiness.ParamRules] = `[]` },
		"garbled rules":  func(r *pb.ScheduledTaskRecord) { r.Params[readiness.ParamRules] = `{` },
	} {
		r := good()
		mutate(r)
		if _, err := reviewDiscoveryInput(r); err == nil {
			t.Errorf("%s admitted", name)
		}
	}
	if _, err := reviewDiscoveryInput(nil); err == nil {
		t.Error("nil task admitted")
	}
}

type discoveryHarness struct {
	deps       reviewDiscoveryDeps
	store      *memory.Store
	task       *pb.ScheduledTaskRecord
	discovered []readiness.DiscoveryInput
	woke       int
	openErr    error
	result     readiness.DiscoveryResult
	runErr     error
}

func newDiscoveryHarness(t *testing.T) *discoveryHarness {
	t.Helper()
	s, store, _ := fsmSchedules(t)
	h := &discoveryHarness{store: store}
	rec := scheduleResponsibility(pb.ReviewMode_REVIEW_MODE_SHADOW)
	if err := s.ReconcileSchedule(t.Context(), rec, console.ReviewScheduleSpec{Cadence: "@every 15m", Rules: []string{"docs/a.md"}}); err != nil {
		t.Fatal(err)
	}
	h.task = storedSchedule(t, store)
	h.deps = reviewDiscoveryDeps{schedules: s, wake: func() { h.woke++ },
		open: func(ctx context.Context, _ *pb.ScheduledTaskRecord) (reviewRun, error) {
			return reviewRun{ctx: ctx, r: rec, login: "hob-bot", claims: &pb.Claims{UserId: "alice"}}, h.openErr
		},
		discover: func(_ context.Context, _ reviewRun, in readiness.DiscoveryInput) (readiness.DiscoveryResult, error) {
			h.discovered = append(h.discovered, in)
			return h.result, h.runErr
		}}
	return h
}

func (h *discoveryHarness) scheduleExists() bool {
	_, err := h.store.Get(memory.BucketScheduledTasks, h.task.Id)
	return err == nil
}

func TestReviewDiscoveryOfADeletedResponsibilityRemovesItsScheduleAndDispatchesNothing(t *testing.T) {
	h := newDiscoveryHarness(t)
	h.openErr = memory.ErrReviewNotFound
	for range 2 {
		if err := h.deps.fire(t.Context(), h.task); err != nil {
			t.Fatal(err)
		}
	}
	if len(h.discovered) != 0 || h.scheduleExists() {
		t.Fatalf("an orphan schedule kept running: discovered=%d exists=%v", len(h.discovered), h.scheduleExists())
	}
}

func TestReviewDiscoveryOrphanRemovalFailureStillDispatchesNothing(t *testing.T) {
	h := newDiscoveryHarness(t)
	h.openErr = memory.ErrReviewNotFound
	h.deps.schedules.apply = func(context.Context, []byte, time.Duration) (any, error) { return nil, errors.New("raft down") }
	if err := h.deps.fire(t.Context(), h.task); err == nil || len(h.discovered) != 0 || !h.scheduleExists() {
		t.Fatalf("a failed removal must be loud and dispatch nothing: %v", err)
	}
}

func TestReviewDiscoveryKeepsItsScheduleWhenTheFailureIsNotAMissingResponsibility(t *testing.T) {
	h := newDiscoveryHarness(t)
	h.openErr = errors.New("review schedule: data contract 13 is not active")
	if err := h.deps.fire(t.Context(), h.task); err == nil || len(h.discovered) != 0 || !h.scheduleExists() {
		t.Fatalf("a dormant or unavailable cluster must not delete schedules: %v", err)
	}
}

func TestReviewDiscoveryRecordsCursorOutcomeAndWakesOnlyWhenQueued(t *testing.T) {
	h := newDiscoveryHarness(t)
	h.task.Params[readiness.ParamCursor] = "acme/app#4"
	h.result = readiness.DiscoveryResult{Cursor: "acme/app#9", Candidates: 12, Visited: 5, Queued: []string{"i1"}, Incomplete: []string{"acme/big"}}
	h.runErr = errors.New("acme/big: incomplete")
	if err := h.deps.fire(t.Context(), h.task); err == nil || !strings.Contains(err.Error(), "acme/big") {
		t.Fatalf("an incomplete pass must be reported: %v", err)
	}
	if len(h.discovered) != 1 || h.discovered[0].Cursor != "acme/app#4" || !slices.Equal(h.discovered[0].RulesPaths, []string{"docs/a.md"}) || h.discovered[0].Responsibility.Id != scheduleTestID {
		t.Fatalf("input %+v", h.discovered)
	}
	if h.task.Params[readiness.ParamCursor] != "acme/app#9" || !strings.Contains(h.task.Params["last_dispatch_status"], "acme/big") || h.woke != 1 {
		t.Fatalf("outcome not recorded: %v woke=%d", h.task.Params, h.woke)
	}
	h.result, h.runErr = readiness.DiscoveryResult{Cursor: "acme/app#9"}, nil
	if err := h.deps.fire(t.Context(), h.task); err != nil || h.woke != 1 {
		t.Fatalf("woke without queued work: %v %d", err, h.woke)
	}
}

func TestReviewDiscoveryHandlerIsDormantWithoutDependencies(t *testing.T) {
	n := &Node{}
	if err := n.runReviewDiscoveryTask(t.Context(), &pb.ScheduledTaskRecord{}); err == nil {
		t.Fatal("unconfigured discovery handler ran")
	}
}
