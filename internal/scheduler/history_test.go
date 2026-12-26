package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestBotHistoryCompletion(t *testing.T) {
	for _, tc := range []struct {
		name, status, outcome string
		fail                  bool
	}{
		{name: "queued", status: "queued", outcome: "queued"},
		{name: "overlap", status: "skipped: previous occurrence is still active", outcome: "skipped: previous occurrence is still active"},
		{name: "disabled", status: "skipped: the Hob is switched off", outcome: "skipped: the Hob is switched off"},
		{name: "error", status: "dispatching", outcome: "dispatch failed", fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node, store := singleNodeRaft(t, "history")
			reg := NewHandlerRegistry()
			at := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
			seedTask(t, node, &pb.ScheduledTaskRecord{Id: "routine", Owner: "bot:worker", HandlerRef: AgentTurnHandlerRef, Schedule: "0 9 * * *", Enabled: true, NextRun: timestamppb.New(at), ClaimedBy: "history"})
			if err := reg.RegisterTask(AgentTurnHandlerRef, func(_ context.Context, task *pb.ScheduledTaskRecord) error {
				task.Params["last_dispatch_status"] = tc.status
				task.Params["last_item_id"] = "occurrence"
				// Force completion through its merge retry, as a checkpoint edit would.
				edited := loadTask(t, store, task.Id)
				edited.Params = map[string]string{"checkpoint": "keep"}
				edited.Enabled = false
				seedTask(t, node, edited)
				if tc.fail {
					return errors.New("private backend details")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			s, err := NewScheduler(Config{NodeID: "history"}, node, reg)
			if err != nil {
				t.Fatal(err)
			}
			s.runTaskHandler(t.Context(), loadTask(t, store, "routine"), at.Add(time.Minute))
			got := loadTask(t, store, "routine")
			if len(got.History) != 1 || got.History[0].Outcome != tc.outcome || !got.History[0].At.AsTime().Equal(at) {
				t.Fatalf("lost occurrence: %v", got.History)
			}
			if got.Enabled || got.Params["checkpoint"] != "keep" || got.ClaimedBy != "" || !got.NextRun.AsTime().After(at) {
				t.Fatalf("lost concurrent edit or completion: %v", got)
			}
			wantInbox := ""
			if tc.status == "queued" || tc.status == "dispatching" {
				wantInbox = "occurrence"
			}
			if got.History[0].InboxItemId != wantInbox {
				t.Fatalf("inbox = %q", got.History[0].InboxItemId)
			}
		})
	}
}

func TestBotHistoryBoundedIdempotentAndOrdered(t *testing.T) {
	node, store := singleNodeRaft(t, "bounded-history")
	reg := NewHandlerRegistry()
	if err := reg.RegisterTask(AgentTurnHandlerRef, func(_ context.Context, task *pb.ScheduledTaskRecord) error {
		task.Params["last_dispatch_status"] = "queued"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s, err := NewScheduler(Config{NodeID: "bounded-history"}, node, reg)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	task := &pb.ScheduledTaskRecord{Id: "routine", Owner: "bot:worker", HandlerRef: AgentTurnHandlerRef, Schedule: "0 9 * * *", Enabled: true}
	for i := range taskHistoryLimit + 4 {
		due := at.Add(time.Duration(i) * time.Minute)
		for range 2 {
			task.NextRun, task.ClaimedBy = timestamppb.New(due), "bounded-history"
			seedTask(t, node, task)
			s.runTaskHandler(t.Context(), loadTask(t, store, task.Id), due.Add(time.Minute))
			task = loadTask(t, store, task.Id)
		}
	}
	task.NextRun, task.ClaimedBy = timestamppb.New(at.Add(-time.Hour)), "bounded-history"
	seedTask(t, node, task)
	s.runTaskHandler(t.Context(), loadTask(t, store, task.Id), at)
	history := loadTask(t, store, task.Id).History
	if len(history) != taskHistoryLimit {
		t.Fatalf("kept %d occurrences", len(history))
	}
	for i, run := range history {
		if run.Outcome != "queued" || run.At.AsTime().Before(at) || i > 0 && !history[i-1].At.AsTime().After(run.At.AsTime()) {
			t.Fatal("duplicate, unordered or unbounded history")
		}
	}
}
