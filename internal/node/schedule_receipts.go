package node

import (
	"context"
	"errors"
	"time"

	"github.com/oklog/ulid/v2"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/scheduler"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

const maxScheduleReceipts = 200

func commitmentReceipt(c *pb.AgentCommitment) console.ScheduleReceipt {
	id, _ := ulid.ParseStrict(c.Id) // validated by the receipt index
	// A stamp means the ULID was minted by the scheduler tool at creation.
	row := console.ScheduleReceipt{ID: c.Id, Kind: "once", TurnID: c.Params[turn.ChatScheduleTurnParam],
		CreatedAt: ulid.Time(id.Time()).UTC().Format(time.RFC3339Nano), DueAt: c.DueAt.AsTime().UTC().Format(time.RFC3339Nano), Status: c.Status}
	row.Title = c.Params["reminder"]
	if row.Title == "" {
		row.Title = "One-time task"
	}
	// Only a reminder records how delivery went; another one-off task is known only to have started.
	if row.Status == "done" && c.Params["last_run_outcome"] == scheduler.OutcomeNeedsApproval {
		row.Status = scheduler.OutcomeNeedsApproval
	} else if row.Status == "done" {
		switch c.Params["reminder_outcome"] {
		case "done", "failed":
			row.Status = c.Params["reminder_outcome"]
		default:
			row.Status = "dispatched"
		}
	}
	if row.Status == "pending" && memory.CommitmentClaimLive(c, time.Now()) {
		row.Status = "dispatching"
	}
	return row
}

func (a *routineAdapter) ScheduleReceipts(ctx context.Context, owner, bot string) ([]console.ScheduleReceipt, error) {
	rows := []console.ScheduleReceipt{}
	err := a.store.VisitChatSchedules(ctx, owner, bot, maxScheduleReceipts, func(record proto.Message) {
		switch record := record.(type) {
		case *pb.AgentCommitment:
			rows = append(rows, commitmentReceipt(record))
		case *pb.ScheduledTaskRecord:
			row := console.ScheduleReceipt{ID: record.Id, Kind: "recurring", TurnID: record.Params[turn.ChatScheduleTurnParam], Title: record.Name,
				CreatedAt: record.CreatedAt.AsTime().UTC().Format(time.RFC3339Nano), Status: "paused", Schedule: record.Schedule, Outcome: record.Params["last_run_outcome"]}
			if record.Enabled {
				row.Status = "scheduled"
				if record.NextRun != nil {
					row.NextRun = record.NextRun.AsTime().UTC().Format(time.RFC3339Nano)
				}
			}
			rows = append(rows, row)
		}
	})
	return rows, err
}

func (a *routineAdapter) CancelChatCommitment(ctx context.Context, owner, bot, id string) error {
	if a.apply == nil {
		return console.ErrUnavailable
	}
	raw, err := a.store.Get(memory.BucketCommitments, id)
	if memory.IsNotFound(err) {
		return console.ErrForbidden
	}
	if err != nil {
		return err
	}
	var c pb.AgentCommitment
	if err := proto.Unmarshal(raw, &c); err != nil {
		return err
	}
	if !memory.IsChatCommitment(&c, owner, bot) {
		return console.ErrForbidden
	}
	if c.Status == "cancelled" {
		return nil
	}
	data, err := memory.CommitmentCancellation(&c, time.Now())
	if err == nil {
		var result any
		result, err = a.apply(ctx, data, 5*time.Second)
		if err == nil {
			err, _ = result.(error)
		}
	}
	if errors.Is(err, memory.ErrClaimConflict) {
		return console.ErrConflict
	}
	return err
}
