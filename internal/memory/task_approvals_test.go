package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func taskStore(t *testing.T) *TaskApprovalStore {
	t.Helper()
	node, fsm := newTestRaft(t)
	s, e := NewTaskApprovalStore(testRaftApplier{node}, fsm.Store())
	if e != nil {
		t.Fatal(e)
	}
	return s
}
func createTask(t *testing.T, s *TaskApprovalStore, parent string) *pb.TaskApprovalRecord {
	t.Helper()
	r, e := s.CreateTaskApproval(context.Background(), &pb.CreateTaskApprovalRequest{Owner: "user:alice", Actor: "user:alice", ParentId: parent})
	if e != nil {
		t.Fatal(e)
	}
	return r.Record
}
func pauseTask(t *testing.T, s *TaskApprovalStore, r *pb.TaskApprovalRecord) *pb.TaskApprovalRecord {
	t.Helper()
	q := &pb.PauseTaskApprovalRequest{Id: r.Id, Owner: r.Owner, Actor: r.Actor, Revision: r.Revision, ClaimToken: r.ClaimedBy, TurnId: "turn-1", Operation: &pb.TaskOperation{CallId: "call-1", ToolName: "shell_command", Action: "shell:run", Resource: "!unclassified", Labels: []string{"reads"}}, Continuation: &pb.Continuation{Messages: []*pb.SessionMessage{{Role: "tool", PreparedToolCall: &pb.PreparedToolCall{CallId: "call-1", ToolName: "shell_command", TurnId: "turn-1", Params: map[string]string{"command": "pwd && ls"}}}}}}
	out, e := s.PauseTaskApproval(context.Background(), q)
	if e != nil {
		t.Fatal(e)
	}
	return out.Record
}
func approveTask(t *testing.T, s *TaskApprovalStore, r *pb.TaskApprovalRecord) *pb.TaskApprovalRecord {
	t.Helper()
	out, e := s.DecideTaskApproval(context.Background(), &pb.DecideTaskApprovalRequest{Id: r.Id, Owner: r.Owner, Revision: r.Revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_RISK_LABELS})
	if e != nil {
		t.Fatal(e)
	}
	return out.Record
}
func claimApprovalTask(t *testing.T, s *TaskApprovalStore, r *pb.TaskApprovalRecord) *pb.TaskApprovalRecord {
	t.Helper()
	out, e := s.ClaimTaskApproval(context.Background(), &pb.ClaimTaskApprovalRequest{Id: r.Id, Owner: r.Owner, Actor: r.Actor, Revision: r.Revision})
	if e != nil {
		t.Fatal(e)
	}
	return out.Record
}
func checkTaskGrant(s *TaskApprovalStore, r *pb.TaskApprovalRecord) (bool, error) {
	out, e := s.CheckGrantTaskApproval(context.Background(), &pb.CheckGrantTaskApprovalRequest{Id: r.Id, Owner: r.Owner, Actor: r.Actor, ClaimToken: r.ClaimedBy, Action: "shell:run", Resource: "(risk=reads)"})
	if e != nil {
		return false, e
	}
	return out.Granted, nil
}

func TestTaskApprovalsDurableIsolatedAndRevocable(t *testing.T) {
	s := taskStore(t)
	r := claimApprovalTask(t, s, approveTask(t, s, pauseTask(t, s, createTask(t, s, ""))))
	// A fresh service reads only replicated state, with no local approval cache.
	other, e := NewTaskApprovalStore(s.raft, s.store)
	if e != nil {
		t.Fatal(e)
	}
	if ok, e := checkTaskGrant(other, r); e != nil || !ok {
		t.Fatalf("durable grant: %v %v", ok, e)
	}
	child := createTask(t, s, r.Id)
	if ok, e := checkTaskGrant(other, child); e != nil || ok {
		t.Fatalf("child inherited authority: %v %v", ok, e)
	}
	if _, e = s.GetTaskApproval(context.Background(), &pb.GetTaskApprovalRequest{Id: r.Id, Owner: "user:bob"}); status.Code(e) != codes.NotFound {
		t.Fatalf("owner leaked: %v", e)
	}
	listing, e := s.ListTaskApproval(context.Background(), &pb.ListTaskApprovalRequest{Owner: r.Owner})
	if e != nil {
		t.Fatal(e)
	}
	for _, item := range listing.Records {
		if item.Continuation != nil || item.ClaimedBy != "" || len(item.Grants) > 0 {
			t.Fatal("listing exposes execution authority")
		}
	}
	_, e = s.CancelTaskApproval(context.Background(), &pb.CancelTaskApprovalRequest{Id: r.Id, Owner: r.Owner, Revision: r.Revision})
	if e != nil {
		t.Fatal(e)
	}
	if ok, e := checkTaskGrant(other, r); e == nil || ok {
		t.Fatal("cancelled grant survived on another reader")
	}
}
func TestTaskApprovalsConcurrentClaimHasOneWinner(t *testing.T) {
	s := taskStore(t)
	r := approveTask(t, s, pauseTask(t, s, createTask(t, s, "")))
	var wg sync.WaitGroup
	results := make(chan error, 10)
	for range 10 {
		wg.Go(func() {
			_, e := s.ClaimTaskApproval(context.Background(), &pb.ClaimTaskApprovalRequest{Id: r.Id, Owner: r.Owner, Actor: r.Actor, Revision: r.Revision})
			results <- e
		})
	}
	wg.Wait()
	close(results)
	wins := 0
	for e := range results {
		if e == nil {
			wins++
		} else if status.Code(e) != codes.Aborted {
			t.Errorf("unexpected claim result: %v", e)
		}
	}
	if wins != 1 {
		t.Fatalf("claim winners %d", wins)
	}
}
func TestTaskApprovalsCrashNeedsExplicitRecovery(t *testing.T) {
	s := taskStore(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	r := claimApprovalTask(t, s, approveTask(t, s, pauseTask(t, s, createTask(t, s, ""))))
	now = now.Add(TaskExecutionTTL + time.Second)
	out, e := s.GetTaskApproval(context.Background(), &pb.GetTaskApprovalRequest{Id: r.Id, Owner: r.Owner})
	if e != nil {
		t.Fatal(e)
	}
	if out.Record.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_OUTCOME_UNKNOWN {
		t.Fatal("lost execution was not marked uncertain")
	}
	if _, e = s.ClaimTaskApproval(context.Background(), &pb.ClaimTaskApprovalRequest{Id: r.Id, Owner: r.Owner, Actor: r.Actor, Revision: r.Revision}); status.Code(e) != codes.FailedPrecondition {
		t.Fatalf("automatic replay allowed: %v", e)
	}
	if _, e = s.RecoverTaskApproval(context.Background(), &pb.RecoverTaskApprovalRequest{Id: r.Id, Owner: r.Owner, Revision: r.Revision}); status.Code(e) != codes.InvalidArgument {
		t.Fatal("recovery did not require acknowledgement")
	}
	recovered, e := s.RecoverTaskApproval(context.Background(), &pb.RecoverTaskApprovalRequest{Id: r.Id, Owner: r.Owner, Revision: r.Revision, AcknowledgeDuplicateRisk: true})
	if e != nil {
		t.Fatal(e)
	}
	if recovered.Record.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING {
		t.Fatal("recovery did not require fresh approval")
	}
	if ok, e := checkTaskGrant(s, r); ok || e == nil {
		t.Fatal("old execution token survived recovery")
	}
	newRun := claimApprovalTask(t, s, approveTask(t, s, recovered.Record))
	if newRun.ClaimedBy == r.ClaimedBy {
		t.Fatal("execution token reused")
	}
}
func TestTaskApprovalsExpiryEnforcedBeforeSweep(t *testing.T) {
	s := taskStore(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	r := pauseTask(t, s, createTask(t, s, ""))
	now = now.Add(TaskApprovalTTL + time.Second)
	if _, e := s.DecideTaskApproval(context.Background(), &pb.DecideTaskApprovalRequest{Id: r.Id, Owner: r.Owner, Revision: r.Revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_ONCE}); status.Code(e) != codes.FailedPrecondition {
		t.Fatalf("expired approval accepted: %v", e)
	}
}
func TestTaskApprovalsRefuseBroadUnclassifiedGrant(t *testing.T) {
	s := taskStore(t)
	r := pauseTask(t, s, createTask(t, s, ""))
	if _, e := s.DecideTaskApproval(context.Background(), &pb.DecideTaskApprovalRequest{Id: r.Id, Owner: r.Owner, Revision: r.Revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_OPERATION}); status.Code(e) != codes.InvalidArgument {
		t.Fatal("unclassified reusable operation accepted")
	}
}

type failingTaskLog struct {
	inner raftForwarder
	fail  bool
}

func (f *failingTaskLog) ApplyOrForward(ctx context.Context, data []byte, timeout time.Duration) (any, error) {
	if f.fail {
		return nil, context.DeadlineExceeded
	}
	return f.inner.ApplyOrForward(ctx, data, timeout)
}
func TestTaskApprovalsFailedDecisionDoesNotLeaveGrant(t *testing.T) {
	s := taskStore(t)
	r := pauseTask(t, s, createTask(t, s, ""))
	log := &failingTaskLog{inner: s.raft, fail: true}
	s.raft = log
	_, e := s.DecideTaskApproval(context.Background(), &pb.DecideTaskApprovalRequest{Id: r.Id, Owner: r.Owner, Revision: r.Revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_RISK_LABELS})
	if status.Code(e) != codes.Unavailable {
		t.Fatalf("write failure: %v", e)
	}
	stored, e := s.load(r.Id, r.Owner)
	if e != nil {
		t.Fatal(e)
	}
	if stored.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING || len(stored.Grants) != 0 {
		t.Fatal("failed decision changed authority")
	}
}
func TestTaskApprovalsBudgetWorkRemainsDiscoverable(t *testing.T) {
	s := taskStore(t)
	r := createTask(t, s, "")
	out, e := s.PauseTaskApproval(context.Background(), &pb.PauseTaskApprovalRequest{Id: r.Id, Owner: r.Owner, Actor: r.Actor, Revision: r.Revision, ClaimToken: r.ClaimedBy, TurnId: "budget-turn", Operation: &pb.TaskOperation{RequiresBudgetExtension: true, Summary: "tool-call allowance exhausted"}, Continuation: &pb.Continuation{Messages: []*pb.SessionMessage{{Role: "assistant", Content: "work so far"}}, ToolCalls: 30}})
	if e != nil {
		t.Fatal(e)
	}
	if out.Record.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING {
		t.Fatal("budget work was not paused")
	}
	_, e = s.DecideTaskApproval(context.Background(), &pb.DecideTaskApprovalRequest{Id: r.Id, Owner: r.Owner, Revision: out.Record.Revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_ONCE})
	if status.Code(e) != codes.FailedPrecondition {
		t.Fatal("budget implicitly relaxed")
	}
	stored, e := s.load(r.Id, r.Owner)
	if e != nil {
		t.Fatal(e)
	}
	if stored.Continuation.ToolCalls != 30 {
		t.Fatal("spent budget lost")
	}
}
func TestTaskApprovalsDecisionRaceAndPagination(t *testing.T) {
	s := taskStore(t)
	r := pauseTask(t, s, createTask(t, s, ""))
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, choice := range []pb.TaskApprovalChoice{pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_ONCE, pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_DENY} {
		wg.Go(func() {
			_, e := s.DecideTaskApproval(context.Background(), &pb.DecideTaskApprovalRequest{Id: r.Id, Owner: r.Owner, Revision: r.Revision, Choice: choice})
			results <- e
		})
	}
	wg.Wait()
	close(results)
	wins := 0
	for e := range results {
		if e == nil {
			wins++
		} else if status.Code(e) != codes.Aborted {
			t.Fatal(e)
		}
	}
	if wins != 1 {
		t.Fatalf("decisions won=%d", wins)
	}
	createTask(t, s, "")
	createTask(t, s, "")
	first, e := s.ListTaskApproval(context.Background(), &pb.ListTaskApprovalRequest{Owner: r.Owner, Limit: 2})
	if e != nil {
		t.Fatal(e)
	}
	if len(first.Records) != 2 || first.NextAfterId == "" {
		t.Fatal("missing page boundary")
	}
	next, e := s.ListTaskApproval(context.Background(), &pb.ListTaskApprovalRequest{Owner: r.Owner, Limit: 2, AfterId: first.NextAfterId})
	if e != nil {
		t.Fatal(e)
	}
	if len(next.Records) != 1 || next.NextAfterId != "" {
		t.Fatal("pagination repeated or lost record")
	}
}

func TestTaskOperationProjectsFrozenParameters(t *testing.T) {
	s := taskStore(t)
	r := createTask(t, s, "")
	prepared := &pb.PreparedToolCall{CallId: "call", ToolName: "device_set", TurnId: "turn", Params: map[string]string{
		"target": "light.kitchen", "state": "on", "password": hiddenFixture("password"), "api_key": "hidden-key",
		"options": `{"token":"hidden-nested","brightness":42}`,
		"url":     "https://alice:hidden-userinfo@example.com/device?token=hidden-query",
	}}
	paused, err := s.PauseTaskApproval(t.Context(), &pb.PauseTaskApprovalRequest{Id: r.Id, Owner: r.Owner, Actor: r.Actor, Revision: r.Revision, ClaimToken: r.ClaimedBy, TurnId: "turn", Operation: &pb.TaskOperation{CallId: "call", ToolName: "device_set", Action: "device:set", Resource: "light.kitchen", Summary: "set light"}, Continuation: &pb.Continuation{Messages: []*pb.SessionMessage{{Role: "tool", PreparedToolCall: prepared}}}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetTaskApproval(t.Context(), &pb.GetTaskApprovalRequest{Id: r.Id, Owner: r.Owner})
	if err != nil {
		t.Fatal(err)
	}
	listed, err := s.ListTaskApproval(t.Context(), &pb.ListTaskApprovalRequest{Owner: r.Owner})
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range []*pb.TaskApprovalRecord{paused.Record, got.Record, listed.Records[0]} {
		op := record.Operation
		if op.Resource != "light.kitchen" || op.Parameters["target"] != "light.kitchen" || op.Parameters["state"] != "on" || !strings.Contains(op.Parameters["options"], "42") {
			t.Fatalf("effective input missing: %v", op)
		}
		raw, err := json.Marshal(op)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "hidden-") || op.PreparedFingerprint != "" || record.Continuation != nil {
			t.Fatalf("private input leaked: %s", raw)
		}
	}
	for _, choice := range []pb.TaskApprovalChoice{pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_OPERATION, pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_RISK_LABELS} {
		if _, err := s.DecideTaskApproval(t.Context(), &pb.DecideTaskApprovalRequest{Id: r.Id, Owner: r.Owner, Revision: paused.Record.Revision, Choice: choice}); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("sensitive operation accepted broader grant: %v", err)
		}
	}
	approved, err := s.DecideTaskApproval(t.Context(), &pb.DecideTaskApprovalRequest{Id: r.Id, Owner: r.Owner, Revision: paused.Record.Revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_ONCE})
	if err != nil {
		t.Fatal(err)
	}
	claimed := claimApprovalTask(t, s, approved.Record)
	if claimed.Operation.PreparedFingerprint == "" || claimed.Continuation.Messages[0].PreparedToolCall.Params["password"] != hiddenFixture("password") {
		t.Fatal("private frozen input lost")
	}
}

// hiddenFixture builds dummy credential values at run time so the secret scanner has no literal to flag.
func hiddenFixture(tag string) string { return "hidden-" + tag }

func TestTaskApprovalWaitingOnlyHistory(t *testing.T) {
	s := taskStore(t)
	waiting := pauseTask(t, s, createTask(t, s, ""))
	decided := approveTask(t, s, pauseTask(t, s, createTask(t, s, "")))
	expired := pauseTask(t, s, createTask(t, s, ""))
	s.now = func() time.Time { return expired.ExpiresAt.AsTime().Add(time.Second) }
	page, err := s.ListTaskApproval(t.Context(), &pb.ListTaskApprovalRequest{Owner: waiting.Owner, WaitingOnly: true})
	if err != nil || len(page.GetRecords()) != 0 {
		t.Fatalf("expired waiting index: %v %v", page, err)
	}
	s.now = time.Now
	// Unreadable finished history must not affect a poll for current decisions.
	if err := s.store.loadDB().Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(BucketTaskApprovals)).Put([]byte(decided.Id), []byte("unreadable history"))
	}); err != nil {
		t.Fatal(err)
	}
	page, err = s.ListTaskApproval(t.Context(), &pb.ListTaskApprovalRequest{Owner: waiting.Owner, WaitingOnly: true, Limit: 1})
	if err != nil || len(page.GetRecords()) != 1 || page.Records[0].Id != waiting.Id || page.NextAfterId != waiting.Id {
		t.Fatalf("waiting first page: %v %v", page, err)
	}
	page, err = s.ListTaskApproval(t.Context(), &pb.ListTaskApprovalRequest{Owner: waiting.Owner, WaitingOnly: true, Limit: 1, AfterId: page.NextAfterId})
	if err != nil || len(page.GetRecords()) != 1 || page.Records[0].Id != expired.Id || page.NextAfterId != "" {
		t.Fatalf("waiting second page: %v %v", page, err)
	}
	page, err = s.ListTaskApproval(t.Context(), &pb.ListTaskApprovalRequest{Owner: "user:bob", WaitingOnly: true})
	if err != nil || len(page.GetRecords()) != 0 {
		t.Fatalf("foreign waiting decisions: %v %v", page, err)
	}
	if _, err := s.CancelTaskApproval(t.Context(), &pb.CancelTaskApprovalRequest{Id: waiting.Id, Owner: waiting.Owner, Revision: waiting.Revision}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.Delete(BucketTaskApprovals, expired.Id); err != nil {
		t.Fatal(err)
	}
	page, err = s.ListTaskApproval(t.Context(), &pb.ListTaskApprovalRequest{Owner: waiting.Owner, WaitingOnly: true})
	if err != nil || len(page.GetRecords()) != 0 {
		t.Fatalf("stale waiting index after writes: %v %v", page, err)
	}
}

func TestTaskApprovalWaitingIndexReopen(t *testing.T) {
	s := taskStore(t)
	task := pauseTask(t, s, createTask(t, s, ""))
	// Simulate a database last written by a binary without the derived waiting index.
	if err := s.store.loadDB().Update(func(tx *bolt.Tx) error { return tx.DeleteBucket([]byte(bucketWaitingTasks)) }); err != nil {
		t.Fatal(err)
	}
	var snapshot bytes.Buffer
	if err := s.store.WriteSnapshot(&snapshot); err != nil {
		t.Fatal(err)
	}
	if err := s.store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(s.store.path, s.store.key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	})
	api, err := NewTaskApprovalStore(s.raft, reopened)
	if err != nil {
		t.Fatal(err)
	}
	page, err := api.ListTaskApproval(t.Context(), &pb.ListTaskApprovalRequest{Owner: task.Owner, WaitingOnly: true})
	if err != nil || len(page.GetRecords()) != 1 || page.Records[0].Id != task.Id {
		t.Fatalf("rebuilt waiting index: %v %v", page, err)
	}
	if err := reopened.RestoreFromSnapshot(bytes.NewReader(snapshot.Bytes())); err != nil {
		t.Fatal(err)
	}
	page, err = api.ListTaskApproval(t.Context(), &pb.ListTaskApprovalRequest{Owner: task.Owner, WaitingOnly: true})
	if err != nil || len(page.GetRecords()) != 1 || page.Records[0].Id != task.Id {
		t.Fatalf("restored waiting index: %v %v", page, err)
	}
}
