package node

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/discovery"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/scheduler"
	"github.com/jmylchreest/lobslaw/internal/tools"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func routineFixture() *pb.ScheduledTaskRecord {
	return &pb.ScheduledTaskRecord{Id: "routine", Owner: "bot:fern", HandlerRef: tools.ScheduleHandlerRef, Schedule: "CRON_TZ=UTC */5 * * * *", Enabled: true, Params: map[string]string{"requested_by": "user:alice"}}
}

func readRoutine(store *memory.Store) (*pb.ScheduledTaskRecord, error) {
	raw, err := store.Get(memory.BucketScheduledTasks, "routine")
	if err != nil {
		return nil, err
	}
	var rec pb.ScheduledTaskRecord
	err = proto.Unmarshal(raw, &rec)
	return &rec, err
}

func TestRoutineUpdateRetriesFSMConflictAndReturnsOtherFailures(t *testing.T) {
	store := crossOwnerTestStore(t)
	write := func(rec *pb.ScheduledTaskRecord) {
		t.Helper()
		raw, err := proto.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Put(memory.BucketScheduledTasks, rec.Id, raw); err != nil {
			t.Fatal(err)
		}
	}
	write(routineFixture())
	ctx := t.Context()
	calls := 0
	a := &routineAdapter{store: store, apply: func(gotCtx context.Context, raw []byte, _ time.Duration) (any, error) {
		if gotCtx != ctx {
			t.Fatal("apply lost the request context")
		}
		calls++
		var entry pb.LogEntry
		if err := proto.Unmarshal(raw, &entry); err != nil {
			t.Fatal(err)
		}
		if calls == 1 {
			winner := routineFixture()
			winner.Revision = 1
			winner.LastRun = timestamppb.Now()
			write(winner)
			return memory.ErrClaimConflict, nil
		}
		rec := entry.GetScheduledTask()
		if entry.GetExpectedRevision() != 1 || rec.GetLastRun() == nil || rec.GetEnabled() {
			t.Fatalf("retry did not preserve the winning revision: %v", &entry)
		}
		write(rec)
		return nil, nil
	}}
	if err := a.SetRoutineEnabled(ctx, "user:alice", "fern", "routine", false); err != nil || calls != 2 {
		t.Fatalf("pause after conflict: %v (calls %d)", err, calls)
	}
	if rec, err := readRoutine(store); err != nil || rec.GetEnabled() {
		t.Fatalf("routine was not paused: %v, %v", rec, err)
	}
	failed := errors.New("write refused")
	a.apply = func(context.Context, []byte, time.Duration) (any, error) { return failed, nil }
	if err := a.SetRoutineEnabled(ctx, "user:alice", "fern", "routine", true); !errors.Is(err, failed) {
		t.Fatalf("FSM failure was hidden: %v", err)
	}
}

func TestRoutineUpdateForwardsFromFollower(t *testing.T) {
	leader, leaderTransport := routineRaftNode(t, "routine-leader", true)
	follower, followerTransport := routineRaftNode(t, "routine-follower", false)
	leaderTransport.Connect(followerTransport.LocalAddr(), followerTransport)
	followerTransport.Connect(leaderTransport.LocalAddr(), leaderTransport)
	if err := leader.raft.WaitForLeader(t.Context(), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := leader.raft.Raft.AddNonvoter("routine-follower", followerTransport.LocalAddr(), 0, 5*time.Second).Error(); err != nil {
		t.Fatal(err)
	}
	seed := &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "routine", Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: routineFixture()}}
	raw, err := proto.Marshal(seed)
	if err != nil {
		t.Fatal(err)
	}
	if result, err := leader.raft.Apply(raw, 5*time.Second); err != nil || result != nil {
		t.Fatalf("could not seed routine: %v, %v", result, err)
	}
	waitForRoutineReplication(t, func() bool {
		rec, err := readRoutine(follower.store)
		return err == nil && rec.GetEnabled() && follower.raft.LeaderAddress() == leaderTransport.LocalAddr()
	})
	server := grpc.NewServer()
	listener := bufconn.Listen(1 << 20)
	pb.RegisterNodeServiceServer(server, discovery.NewService(discovery.NewRegistry(), types.NodeInfo{ID: "routine-leader"}, nil, nil, leader.raft))
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	follower.raft.SetLeaderDialer(func(_ context.Context, addr string) (*grpc.ClientConn, error) {
		if addr != string(leaderTransport.LocalAddr()) {
			return nil, errors.New("unexpected leader address")
		}
		return grpc.NewClient("passthrough:///routine-leader", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
	})
	adapter := follower.newRoutineLister().(*routineAdapter)
	if err := adapter.SetRoutineEnabled(t.Context(), "user:alice", "fern", "routine", false); err != nil {
		t.Fatalf("follower could not pause routine: %v", err)
	}
	if rec, err := readRoutine(leader.store); err != nil || rec.GetEnabled() {
		t.Fatalf("leader did not commit the pause: %v, %v", rec, err)
	}
	waitForRoutineReplication(t, func() bool {
		rec, err := readRoutine(follower.store)
		return err == nil && !rec.GetEnabled()
	})
}

func waitForRoutineReplication(t *testing.T, ready func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if ready() {
			return
		}
	}
	t.Fatal("routine did not replicate to the follower")
}

func routineRaftNode(t *testing.T, id string, bootstrap bool) (*Node, *raft.InmemTransport) {
	t.Helper()
	store := crossOwnerTestStore(t)
	addr, transport := raft.NewInmemTransport(raft.ServerAddress(id))
	rn, err := memory.NewRaft(memory.RaftConfig{NodeID: id, LocalAddr: addr, Transport: transport, DataDir: t.TempDir(), Bootstrap: bootstrap}, memory.NewFSM(store))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rn.Shutdown() })
	return &Node{store: store, raft: rn, scheduler: &scheduler.Scheduler{}}, transport
}
