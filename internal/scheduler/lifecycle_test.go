package scheduler

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/lifecycle"
	"github.com/jmylchreest/lobslaw/internal/memory"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// newLifecycleScheduler returns a scheduler whose handlers run in a group the test can drain.
func newLifecycleScheduler(t *testing.T, reg *HandlerRegistry) (*Scheduler, *memory.RaftNode, *lifecycle.Group) {
	t.Helper()
	node, _ := singleNodeRaft(t, "n1")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	group := lifecycle.NewGroup(log)
	s, err := NewScheduler(Config{NodeID: "n1", ClaimTTL: time.Minute, Logger: log, Background: group}, node, reg)
	if err != nil {
		t.Fatal(err)
	}
	return s, node, group
}

func seedDueTask(t *testing.T, s *Scheduler, node *memory.RaftNode, id, handler string) *lobslawv1.ScheduledTaskRecord {
	t.Helper()
	seedTask(t, node, &lobslawv1.ScheduledTaskRecord{
		Id: id, Schedule: "* * * * *", HandlerRef: handler, Enabled: true,
		NextRun: timestamppb.New(time.Now().Add(-time.Second)),
	})
	rec, err := s.loadTask(id)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func drain(t *testing.T, g *lifecycle.Group) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := g.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestSchedulerPanickingHandlerCompletesItsClaim(t *testing.T) {
	t.Parallel()
	reg := NewHandlerRegistry()
	_ = reg.RegisterTask("boom", func(context.Context, *lobslawv1.ScheduledTaskRecord) error { panic("handler bug") })
	s, node, group := newLifecycleScheduler(t, reg)

	s.tryFireTask(t.Context(), seedDueTask(t, s, node, "t1", "boom"), time.Now())
	drain(t, group)

	got, err := s.loadTask("t1")
	if err != nil {
		t.Fatal(err)
	}
	if got.ClaimedBy != "" {
		t.Errorf("claim still held by %q after a panic", got.ClaimedBy)
	}
	if got.LastRun == nil || got.Params["last_error"] != lifecycle.ErrPanic.Error() {
		t.Errorf("panic not recorded as a failed run: last_run=%v last_error=%q", got.LastRun, got.Params["last_error"])
	}
}

func TestSchedulerLeavesRecordUnclaimedAtCapacity(t *testing.T) {
	t.Parallel()
	reg := NewHandlerRegistry()
	started, release := make(chan string, maxRunningHandlers+1), make(chan struct{})
	_ = reg.RegisterTask("block", func(_ context.Context, task *lobslawv1.ScheduledTaskRecord) error {
		started <- task.Id
		<-release
		return nil
	})
	s, node, group := newLifecycleScheduler(t, reg)

	now := time.Now()
	for i := range maxRunningHandlers {
		s.tryFireTask(t.Context(), seedDueTask(t, s, node, fmt.Sprintf("busy-%d", i), "block"), now)
		<-started
	}
	extra := seedDueTask(t, s, node, "extra", "block")
	s.tryFireTask(t.Context(), extra, now)
	if got, _ := s.loadTask("extra"); got.ClaimedBy != "" || got.Revision != extra.Revision {
		t.Fatalf("a record past capacity was claimed: claimed_by=%q revision=%d", got.ClaimedBy, got.Revision)
	}

	// The next pass, once a handler has finished, takes the record it left.
	close(release)
	if !eventually(t, func() bool { s.tryFireTask(t.Context(), extra, now); return len(started) > 0 }) {
		t.Fatal("the record left at capacity never ran")
	}
	if id := <-started; id != "extra" {
		t.Fatalf("retry ran %q, want extra", id)
	}
	drain(t, group)
}

// eventually polls cond until it holds or five seconds pass.
func eventually(t *testing.T, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
	return true
}

func TestSchedulerClaimConflictsReturnTheirSlots(t *testing.T) {
	t.Parallel()
	reg := NewHandlerRegistry()
	_ = reg.RegisterTask("ok", func(context.Context, *lobslawv1.ScheduledTaskRecord) error { return nil })
	s, node, group := newLifecycleScheduler(t, reg)

	now := time.Now()
	for i := range maxRunningHandlers + 2 {
		stale := seedDueTask(t, s, node, fmt.Sprintf("stale-%d", i), "ok")
		stale.Revision++
		s.tryFireTask(t.Context(), stale, now)

		id := fmt.Sprintf("stale-commitment-%d", i)
		seedCommitment(t, node, &lobslawv1.AgentCommitment{Id: id, Status: string(statusPending), HandlerRef: "ok", DueAt: timestamppb.New(now)})
		commitment := loadCommitment(t, node, id)
		commitment.Revision++
		s.tryFireCommitment(t.Context(), commitment, now)
	}
	s.tryFireTask(t.Context(), seedDueTask(t, s, node, "valid", "ok"), now)
	drain(t, group)

	if got, _ := s.loadTask("valid"); got.LastRun == nil {
		t.Fatal("a valid task could not claim after claim conflicts; slots leaked")
	}
}

func TestSchedulerStoppedGroupReleasesClaimAndSlot(t *testing.T) {
	t.Parallel()
	reg := NewHandlerRegistry()
	_ = reg.RegisterTask("ok", func(context.Context, *lobslawv1.ScheduledTaskRecord) error {
		t.Error("a handler ran after the group stopped")
		return nil
	})
	s, node, group := newLifecycleScheduler(t, reg)
	drain(t, group)

	s.tryFireTask(t.Context(), seedDueTask(t, s, node, "late", "ok"), time.Now())

	if got, _ := s.loadTask("late"); got.ClaimedBy != "" {
		t.Errorf("claim held by %q although nothing ran", got.ClaimedBy)
	}
	if n := len(s.running); n != 0 {
		t.Errorf("%d slots held after a refused launch", n)
	}
}

func TestSchedulerPanickingIdempotentCommitmentEndsDone(t *testing.T) {
	t.Parallel()
	reg := NewHandlerRegistry()
	_ = reg.RegisterCommitment("boom", func(context.Context, *lobslawv1.AgentCommitment) error { panic("handler bug") }, Idempotent())
	s, node, group := newLifecycleScheduler(t, reg)

	seedCommitment(t, node, &lobslawv1.AgentCommitment{
		Id: "c1", Status: string(statusPending), HandlerRef: "boom",
		DueAt: timestamppb.New(time.Now().Add(-time.Second)),
	})
	s.tryFireCommitment(t.Context(), loadCommitment(t, node, "c1"), time.Now())
	drain(t, group)

	got := loadCommitment(t, node, "c1")
	if got.Status != string(statusDone) || got.ClaimedBy != "" {
		t.Fatalf("panicking idempotent commitment left status=%q claimed_by=%q, want done and unclaimed", got.Status, got.ClaimedBy)
	}
}
