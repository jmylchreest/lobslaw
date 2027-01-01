package console

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type historyRoutines struct{ tasks []*pb.ScheduledTaskRecord }

// TasksForOwner fails so routine history must read every owned bot in one pass.
func (r historyRoutines) TasksForOwner(string) ([]*pb.ScheduledTaskRecord, error) {
	return nil, errors.New("routine history scanned the schedules once per bot")
}

func (r historyRoutines) TasksForOwners(owners []string) (map[string][]*pb.ScheduledTaskRecord, error) {
	out := map[string][]*pb.ScheduledTaskRecord{}
	for _, owner := range owners {
		out[owner] = r.tasks
	}
	return out, nil
}

type historyInbox struct {
	InboxAPI
	item *pb.BotInboxItem
}

func (i historyInbox) Get(context.Context, string, string) (*pb.BotInboxItem, error) {
	return i.item, nil
}

type historyTasks struct {
	TaskApprovalAPI
	record *pb.TaskApprovalRecord
	fail   bool
	owner  string
}

func (a *historyTasks) GetTaskApproval(_ context.Context, req *pb.GetTaskApprovalRequest) (*pb.GetTaskApprovalResponse, error) {
	a.owner = req.Owner
	if a.fail {
		return nil, errors.New("private task backend error")
	}
	return &pb.GetTaskApprovalResponse{Record: a.record}, nil
}

type routineHistoryReader interface {
	RoutineHistory(context.Context, *types.Claims) ([]types.RoutineHistory, error)
	ResolveRoutineTasks(context.Context, string, []types.RoutineHistory, TaskApprovalAPI)
}

func historyReader(t *testing.T, svc *Service) routineHistoryReader {
	t.Helper()
	reader, ok := any(svc).(routineHistoryReader)
	if !ok {
		t.Fatal("routine history is unavailable")
	}
	return reader
}

func TestRoutineHistoryOwnerAndEvidence(t *testing.T) {
	t.Parallel()
	at := timestamppb.New(time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC))
	task := &pb.ScheduledTaskRecord{Id: "routine", Owner: "bot:worker", Name: "Daily brief", Schedule: "CRON_TZ=Europe/London 0 9 * * *", NextRun: at, Params: map[string]string{"requested_by": "user:alice"}, History: []*pb.ScheduledTaskRun{{At: at, Outcome: "queued", InboxItemId: "item"}}}
	bot := &pb.BotRecord{Id: "worker", Owner: "user:alice"}
	item := &pb.BotInboxItem{Id: "item", Recipient: "worker", RequestedBy: "user:alice", Sender: "schedule:routine:always", TaskId: "task", Status: pb.InboxStatus_INBOX_STATUS_WAITING}
	svc := New(Config{Bots: &testBots{rec: bot}, Routines: historyRoutines{tasks: []*pb.ScheduledTaskRecord{task}}, Inbox: historyInbox{item: item}})
	reader := historyReader(t, svc)
	claims := &types.Claims{UserID: "alice"}
	rows, err := reader.RoutineHistory(t.Context(), claims)
	if err != nil || len(rows) != 1 {
		t.Fatalf("history: %v %v", rows, err)
	}
	h := rows[0].History[0]
	if rows[0].Owner != "user:alice" || rows[0].Source != "bot" || rows[0].Timezone != "Europe/London" || h.Inbox != "item" || h.Task != "task" || h.Execution != "waiting" || h.Delivery != "unknown" {
		t.Fatalf("projection: %+v %+v", rows[0], h)
	}
	for _, tc := range []struct {
		name    string
		change  func()
		restore func()
	}{
		{name: "requester changed", change: func() { task.Params["requested_by"] = "user:bob" }, restore: func() { task.Params["requested_by"] = "user:alice" }},
		{name: "requester missing", change: func() { delete(task.Params, "requested_by") }, restore: func() { task.Params["requested_by"] = "user:alice" }},
		{name: "bot transferred", change: func() { bot.Owner = "user:bob" }, restore: func() { bot.Owner = "user:alice" }},
		{name: "wrong bot", change: func() { task.Owner = "bot:other" }, restore: func() { task.Owner = "bot:worker" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.change()
			defer tc.restore()
			rows, err := reader.RoutineHistory(t.Context(), claims)
			if err != nil || len(rows) != 0 {
				t.Fatalf("foreign history: %v %v", rows, err)
			}
		})
	}
	task.Schedule = "0 9 * * *"
	rows, err = reader.RoutineHistory(t.Context(), claims)
	if err != nil || rows[0].Timezone != "unknown" {
		t.Fatal("invented a missing time zone")
	}
	item.RequestedBy = "user:bob"
	rows, err = reader.RoutineHistory(t.Context(), claims)
	if err != nil || rows[0].History[0].Task != "" || rows[0].History[0].Inbox != "" || rows[0].History[0].Execution != "unknown" {
		t.Fatal("followed a foreign inbox reference")
	}
	if _, err := reader.RoutineHistory(t.Context(), nil); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("anonymous history: %v", err)
	}
}

func TestRoutineHistoryResolvesOwnerTaskState(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, owner, approval, execution string
		fail                             bool
	}{
		{name: "waiting", owner: "user:alice", approval: "pending", execution: "waiting"},
		{name: "foreign task", owner: "user:bob", approval: "unknown", execution: "unknown"},
		{name: "unavailable", owner: "user:alice", approval: "unknown", execution: "unknown", fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := []types.RoutineHistory{{Owner: "user:alice", History: []types.RoutineOccurrence{{Task: "task", Execution: "unknown", Approval: "unknown", Delivery: "unknown"}}}}
			api := &historyTasks{record: &pb.TaskApprovalRecord{Id: "task", Owner: tc.owner, State: pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING}, fail: tc.fail}
			historyReader(t, New(Config{})).ResolveRoutineTasks(t.Context(), "user:alice", rows, api)
			h := rows[0].History[0]
			if api.owner != "user:alice" || h.Approval != tc.approval || h.Execution != tc.execution || h.Delivery != "unknown" {
				t.Fatalf("state: %+v", h)
			}
			if (tc.fail || tc.owner != "user:alice") && h.Task != "" {
				t.Fatal("exposed an unverified task")
			}
		})
	}
}

type failingRoutines struct{ RoutineAPI }

func (failingRoutines) TasksForOwners([]string) (map[string][]*pb.ScheduledTaskRecord, error) {
	return nil, errors.New("schedules unavailable")
}

// A caller with no bots needs no schedule read, so a failing store cannot hide their Hearth history.
func TestRoutineHistorySkipsScheduleReadWithoutOwnedBots(t *testing.T) {
	t.Parallel()
	svc := New(Config{Bots: &testBots{rec: &pb.BotRecord{Id: "worker", Owner: "user:bob"}}, Routines: failingRoutines{}})
	rows, err := historyReader(t, svc).RoutineHistory(t.Context(), &types.Claims{UserID: "alice"})
	if err != nil || len(rows) != 0 {
		t.Fatalf("history without owned bots: %v %v", rows, err)
	}
}

func TestRoutineHistoryKeepsFailedOccurrenceAfterModelCompletion(t *testing.T) {
	t.Parallel()
	rows := []types.RoutineHistory{{Owner: "user:alice", History: []types.RoutineOccurrence{{Task: "task", Execution: "failed"}}}}
	api := &historyTasks{record: &pb.TaskApprovalRecord{Id: "task", Owner: "user:alice", State: pb.TaskApprovalState_TASK_APPROVAL_STATE_COMPLETED}}
	New(Config{}).ResolveRoutineTasks(t.Context(), "user:alice", rows, api)
	if got := rows[0].History[0]; got.Execution != "failed" || got.Approval != "none pending" {
		t.Fatalf("model completion hid the failed occurrence: %+v", got)
	}
}
