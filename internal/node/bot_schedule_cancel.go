package node

import (
	"context"
	"errors"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/internal/memory"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

const botScheduleCancelAttempts = 3

// activeBotSchedules lists the ids of a bot's enabled recurring routines and pending one-time commitments.
func (a *routineAdapter) activeBotSchedules(bot string) (tasks, commitments []string, err error) {
	owner := "bot:" + bot
	err = a.store.ForEach(memory.BucketScheduledTasks, func(id string, raw []byte) error {
		var rec pb.ScheduledTaskRecord
		if proto.Unmarshal(raw, &rec) == nil && rec.GetOwner() == owner && rec.GetEnabled() {
			tasks = append(tasks, id)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	err = a.store.ForEach(memory.BucketCommitments, func(id string, raw []byte) error {
		var rec pb.AgentCommitment
		if proto.Unmarshal(raw, &rec) == nil && rec.GetOwner() == owner && rec.GetStatus() == "pending" {
			commitments = append(commitments, id)
		}
		return nil
	})
	return tasks, commitments, err
}

// CountBotSchedules counts the schedules that deleting the bot would cancel.
func (a *routineAdapter) CountBotSchedules(_ context.Context, bot string) (int, error) {
	tasks, commitments, err := a.activeBotSchedules(bot)
	return len(tasks) + len(commitments), err
}

// CancelBotSchedules disables a bot's routines and cancels its pending commitments, keeping every record.
func (a *routineAdapter) CancelBotSchedules(ctx context.Context, bot string) (int, error) {
	if a.apply == nil {
		return 0, console.ErrUnavailable
	}
	tasks, commitments, err := a.activeBotSchedules(bot)
	if err != nil {
		return 0, err
	}
	cancelled := 0
	for _, id := range tasks {
		ok, err := a.retryCancel(ctx, func() (bool, error) { return a.disableTask(ctx, id) })
		if err != nil {
			return cancelled, err
		}
		if ok {
			cancelled++
		}
	}
	for _, id := range commitments {
		ok, err := a.retryCancel(ctx, func() (bool, error) { return a.cancelCommitment(ctx, id) })
		if err != nil {
			return cancelled, err
		}
		if ok {
			cancelled++
		}
	}
	return cancelled, nil
}

// retryCancel re-reads and retries a revision conflict; a record that keeps changing is reported, not skipped.
func (a *routineAdapter) retryCancel(ctx context.Context, step func() (bool, error)) (bool, error) {
	for range botScheduleCancelAttempts {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		ok, err := step()
		if !errors.Is(err, memory.ErrClaimConflict) {
			return ok, err
		}
	}
	return false, console.ErrConflict
}

func (a *routineAdapter) disableTask(ctx context.Context, id string) (bool, error) {
	raw, err := a.store.Get(memory.BucketScheduledTasks, id)
	if memory.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var rec pb.ScheduledTaskRecord
	if err := proto.Unmarshal(raw, &rec); err != nil {
		return false, err
	}
	if !rec.Enabled {
		return false, nil
	}
	rec.Enabled = false
	data, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_CLAIM, Id: rec.Id, ExpectedRevision: &rec.Revision, ExpectedClaimer: rec.ClaimedBy, Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: &rec}})
	if err != nil {
		return false, err
	}
	return true, a.applyEntry(ctx, data)
}

func (a *routineAdapter) cancelCommitment(ctx context.Context, id string) (bool, error) {
	raw, err := a.store.Get(memory.BucketCommitments, id)
	if memory.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var rec pb.AgentCommitment
	if err := proto.Unmarshal(raw, &rec); err != nil {
		return false, err
	}
	if rec.Status != "pending" {
		return false, nil
	}
	data, err := memory.CommitmentCancellation(&rec, time.Now())
	if err != nil {
		// A live claim means the commitment is firing now; it cannot be stopped from here.
		return false, nil
	}
	return true, a.applyEntry(ctx, data)
}

func (a *routineAdapter) applyEntry(ctx context.Context, data []byte) error {
	resp, err := a.apply(ctx, data, 5*time.Second)
	if err == nil {
		err, _ = resp.(error)
	}
	return err
}
