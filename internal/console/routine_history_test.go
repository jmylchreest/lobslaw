package console

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/github/readiness"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type labelledRoutines struct{ historyRoutines }

func (r labelledRoutines) TasksForOwner(string) ([]*pb.ScheduledTaskRecord, error) {
	return r.tasks, nil
}

func TestReviewScheduleLabelsUseCurrentRepositoriesWithoutChangingStoredTasks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, want string
		repos      []string
	}{
		{"one repository", "Checks jmylchreest/lobslaw pull requests", []string{"jmylchreest/lobslaw"}},
		{"several repositories", "Checks 3 repositories' pull requests", []string{"acme/one", "acme/two", "acme/three"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newReviewHarness(t)
			rec := h.create(t)
			h.store.recs[rec.ID].Repositories = tc.repos
			task := &pb.ScheduledTaskRecord{Id: readiness.DiscoveryScheduleID(rec.ID), Owner: "bot:worker", Name: "Native review discovery " + rec.ID, HandlerRef: readiness.DiscoveryHandlerRef, Params: map[string]string{readiness.ParamRequestedBy: "user:alice", readiness.ParamResponsibility: rec.ID}}
			original := proto.Clone(task).(*pb.ScheduledTaskRecord)
			h.svc.cfg.Routines = labelledRoutines{historyRoutines{tasks: []*pb.ScheduledTaskRecord{task}}}
			check := func(want string) {
				t.Helper()
				routines, err := h.svc.Routines(t.Context(), h.alice, "worker")
				if err != nil || len(routines) != 1 || routines[0].Name != want {
					t.Fatalf("routine label: %+v, %v; want %q", routines, err, want)
				}
				history, err := h.svc.RoutineHistory(t.Context(), h.alice)
				if err != nil || len(history) != 1 || history[0].Title != want {
					t.Fatalf("schedule and Coming up label: %+v, %v; want %q", history, err, want)
				}
				if !proto.Equal(task, original) {
					t.Fatal("presentation changed the stored task")
				}
			}
			check(tc.want)
			h.store.recs[rec.ID].Repositories = []string{"acme/changed"}
			check("Checks acme/changed pull requests")
			delete(h.store.recs, rec.ID)
			check("Checks pull requests")
		})
	}
}

func TestRoutineNamesOnlyResolveBoundReviewDiscoveryTasks(t *testing.T) {
	t.Parallel()
	h := newReviewHarness(t)
	rec := h.create(t)
	task := &pb.ScheduledTaskRecord{Id: readiness.DiscoveryScheduleID(rec.ID), Owner: "bot:worker", Name: "Keep this name", HandlerRef: readiness.DiscoveryHandlerRef, Params: map[string]string{readiness.ParamRequestedBy: "user:alice", readiness.ParamResponsibility: rec.ID}}
	for _, tc := range []struct {
		name   string
		change func(*pb.ScheduledTaskRecord)
		want   string
	}{
		{"ordinary routine", func(r *pb.ScheduledTaskRecord) { r.HandlerRef = "agent:turn" }, "Keep this name"},
		{"different identity", func(r *pb.ScheduledTaskRecord) { r.Id = "other" }, "Keep this name"},
		{"different requester", func(r *pb.ScheduledTaskRecord) { r.Params[readiness.ParamRequestedBy] = "user:bob" }, "Checks pull requests"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := proto.Clone(task).(*pb.ScheduledTaskRecord)
			tc.change(changed)
			if got := h.svc.routineName(t.Context(), "user:alice", "worker", changed); got != tc.want {
				t.Fatalf("label %q; want %q", got, tc.want)
			}
		})
	}
}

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
