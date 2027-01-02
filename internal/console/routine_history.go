package console

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jmylchreest/lobslaw/internal/github/readiness"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// RoutineHistory repeats ownership checks before following durable occurrence references.
func (s *Service) RoutineHistory(ctx context.Context, claims *types.Claims) ([]types.RoutineHistory, error) {
	owner, err := caller(ctx, claims)
	if err != nil {
		return nil, err
	}
	if s.cfg.Bots == nil || s.cfg.Routines == nil {
		return nil, ErrUnavailable
	}
	bots, err := s.cfg.Bots.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list routine bots: %w", err)
	}
	owners := []string{}
	for _, bot := range bots {
		if bot.Owner == owner {
			owners = append(owners, "bot:"+bot.Id)
		}
	}
	out := []types.RoutineHistory{}
	if len(owners) == 0 {
		return out, nil
	}
	byOwner, err := s.cfg.Routines.TasksForOwners(owners)
	if err != nil {
		return nil, fmt.Errorf("list bot routines: %w", err)
	}
	for _, bot := range bots {
		if bot.Owner != owner {
			continue
		}
		if receipts, ok := s.cfg.Routines.(receiptStore); ok {
			// One hob's unreadable reminders must not hide every other routine.
			if rows, err := receipts.ScheduleReceipts(ctx, owner, bot.Id); err != nil {
				slog.Warn("routine history: listing reminders", "bot_id", bot.Id, "err", err)
			} else {
				out = append(out, chatReminderHistory(rows, owner, bot)...)
			}
		}
		for _, task := range byOwner["bot:"+bot.Id] {
			if task.Owner != "bot:"+bot.Id || task.Params["requested_by"] != owner {
				continue
			}
			row := types.RoutineHistory{ID: task.Id, Source: "bot", Owner: owner, Bot: bot.Id, Team: bot.GroupId, Title: s.routineName(ctx, owner, bot.Id, task), Timezone: "unknown", Schedule: task.Schedule, Paused: !task.Enabled, History: []types.RoutineOccurrence{}}
			if zone, _, ok := strings.Cut(task.Schedule, " "); ok {
				if value, ok := strings.CutPrefix(zone, "CRON_TZ="); ok {
					row.Timezone = value
				} else if value, ok := strings.CutPrefix(zone, "TZ="); ok {
					row.Timezone = value
				}
			}
			if task.NextRun != nil {
				row.NextRun = task.NextRun.AsTime().UTC().Format(time.RFC3339Nano)
			}
			for _, run := range task.History {
				if run.GetAt() == nil {
					continue
				}
				h := types.RoutineOccurrence{At: run.At.AsTime().UTC().Format(time.RFC3339Nano), Outcome: run.Outcome, Execution: "unknown", Approval: "unknown", Delivery: "unknown"}
				if run.InboxItemId != "" && s.cfg.Inbox != nil {
					item, err := s.cfg.Inbox.Get(ctx, bot.Id, run.InboxItemId)
					if err == nil && item != nil && item.Recipient == bot.Id && item.RequestedBy == owner && strings.HasPrefix(item.Sender, "schedule:"+task.Id+":") {
						h.Inbox, h.Task = item.Id, item.TaskId
						h.Execution = strings.ToLower(strings.TrimPrefix(item.Status.String(), "INBOX_STATUS_"))
					}
				}
				row.History = append(row.History, h)
			}
			out = append(out, row)
		}
	}
	return out, nil
}

func chatReminderHistory(rows []ScheduleReceipt, owner string, bot *pb.BotRecord) []types.RoutineHistory {
	out := []types.RoutineHistory{}
	for _, receipt := range rows {
		if receipt.Kind != "once" {
			continue
		}
		row := types.RoutineHistory{ID: receipt.ID, Source: "commitment", Owner: owner, Bot: bot.Id, Team: bot.GroupId, Title: receipt.Title, Timezone: "unknown", Schedule: "", Paused: receipt.Status != "pending", History: []types.RoutineOccurrence{}}
		if receipt.Status == "pending" {
			row.NextRun = receipt.DueAt
		} else {
			row.History = append(row.History, types.RoutineOccurrence{At: receipt.DueAt, Outcome: receipt.Status, Execution: receipt.Status, Approval: "none pending", Delivery: "unknown"})
		}
		out = append(out, row)
	}
	return out
}

// routineName reflects repository edits in existing review schedules without rewriting their stored names.
func (s *Service) routineName(ctx context.Context, owner, botID string, task *pb.ScheduledTaskRecord) string {
	id := task.Params[readiness.ParamResponsibility]
	if task.HandlerRef != readiness.DiscoveryHandlerRef || task.Id != readiness.DiscoveryScheduleID(id) || id == "" {
		return task.Name
	}
	const fallback = "Checks pull requests"
	if s.cfg.Reviews == nil || task.Params[readiness.ParamRequestedBy] != owner {
		return fallback
	}
	rec, err := s.cfg.Reviews.GetResponsibility(ctx, owner, botID, id)
	if err != nil || rec == nil {
		return fallback
	}
	switch len(rec.Repositories) {
	case 0:
		return fallback
	case 1:
		return "Checks " + rec.Repositories[0] + " pull requests"
	default:
		return fmt.Sprintf("Checks %d repositories' pull requests", len(rec.Repositories))
	}
}

// ResolveRoutineTasks reads only owner-bound tasks and exposes no continuation or result text.
func (s *Service) ResolveRoutineTasks(ctx context.Context, owner string, rows []types.RoutineHistory, api TaskApprovalAPI) {
	for i := range rows {
		if rows[i].Owner != owner {
			continue
		}
		for j := range rows[i].History {
			h := &rows[i].History[j]
			if api == nil {
				h.Task = ""
			}
			if h.Task == "" {
				continue
			}
			resp, err := api.GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Id: h.Task, Owner: owner})
			if err != nil || resp.GetRecord().GetOwner() != owner || resp.GetRecord().GetId() != h.Task {
				h.Task = ""
				continue
			}
			task := resp.Record
			if _, known := pb.TaskApprovalState_name[int32(task.State)]; !known || task.State == pb.TaskApprovalState_TASK_APPROVAL_STATE_UNSPECIFIED {
				continue
			}
			if h.Execution != "failed" || task.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_COMPLETED {
				h.Execution = strings.ToLower(strings.TrimPrefix(task.State.String(), "TASK_APPROVAL_STATE_"))
			}
			h.Approval = "none pending"
			if task.State == pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING {
				h.Approval = "pending"
			}
		}
	}
}
