package node

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

const maxScheduleReceipts = 200

func hasScheduleReceipt(params map[string]string, owner string) bool {
	return params[turn.ChatScheduleTurnParam] != "" && params["requested_by"] == owner
}

func commitmentReceipt(c *pb.AgentCommitment, owner, bot string) (console.ScheduleReceipt, bool) {
	id, err := ulid.ParseStrict(c.Id)
	if err != nil || c.Owner != "bot:"+bot || c.HandlerRef != tools.CommitmentHandlerRef || c.Params["channel"] != "bot" || c.Params["chat_id"] != bot || !hasScheduleReceipt(c.Params, owner) || c.DueAt == nil {
		return console.ScheduleReceipt{}, false
	}
	// A stamp means the ULID was minted by the scheduler tool at creation.
	row := console.ScheduleReceipt{ID: c.Id, Kind: "once", TurnID: c.Params[turn.ChatScheduleTurnParam],
		CreatedAt: ulid.Time(id.Time()).UTC().Format(time.RFC3339Nano), DueAt: c.DueAt.AsTime().UTC().Format(time.RFC3339Nano), Status: c.Status}
	row.Title = c.Params["reminder"]
	if row.Title == "" {
		row.Title = "One-time task"
	}
	if row.Status == "pending" && c.ClaimedBy != "" {
		row.Status = "dispatching"
	}
	return row, true
}

func (a *routineAdapter) ScheduleReceipts(ctx context.Context, owner, bot string) ([]console.ScheduleReceipt, error) {
	rows := []console.ScheduleReceipt{}
	add := func(row console.ScheduleReceipt) {
		rows = append(rows, row)
		// Minted ULIDs sort by creation time. Bound the retained response
		// even when a workspace has accumulated a long scheduler history.
		if len(rows) > 2*maxScheduleReceipts {
			rows = latestScheduleReceipts(rows)
		}
	}
	if err := a.store.ForEach(memory.BucketCommitments, func(_ string, raw []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var c pb.AgentCommitment
		if proto.Unmarshal(raw, &c) == nil {
			if row, ok := commitmentReceipt(&c, owner, bot); ok {
				add(row)
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	err := a.store.ForEach(memory.BucketScheduledTasks, func(_ string, raw []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var task pb.ScheduledTaskRecord
		if proto.Unmarshal(raw, &task) != nil || task.Owner != "bot:"+bot || task.HandlerRef != tools.ScheduleHandlerRef || !hasScheduleReceipt(task.Params, owner) || task.CreatedAt == nil {
			return nil
		}
		row := console.ScheduleReceipt{ID: task.Id, Kind: "recurring", TurnID: task.Params[turn.ChatScheduleTurnParam], Title: task.Name,
			CreatedAt: task.CreatedAt.AsTime().UTC().Format(time.RFC3339Nano), Status: "paused", Schedule: task.Schedule}
		if task.Enabled {
			row.Status = "scheduled"
			if task.NextRun != nil {
				row.NextRun = task.NextRun.AsTime().UTC().Format(time.RFC3339Nano)
			}
		}
		add(row)
		return nil
	})
	return latestScheduleReceipts(rows), err
}

func latestScheduleReceipts(rows []console.ScheduleReceipt) []console.ScheduleReceipt {
	slices.SortFunc(rows, func(a, b console.ScheduleReceipt) int { return strings.Compare(b.ID, a.ID) })
	return rows[:min(len(rows), maxScheduleReceipts)]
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
	if _, ok := commitmentReceipt(&c, owner, bot); !ok {
		return console.ErrForbidden
	}
	if c.Status == "cancelled" {
		return nil
	}
	data, err := memory.CommitmentCancellation(&c)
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
