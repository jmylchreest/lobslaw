package memory

import (
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestWatchApplyCommitsOneTransactionAndReplaysOnce(t *testing.T) {
	t.Parallel()
	s := newContractOutboxStore(t, 4)
	fsm := NewFSM(s)
	c := &pb.AgentCommitment{Id: "watch", HandlerRef: "agent:watch", Status: "pending"}
	for i, step := range []string{"create", "claim", "report and re-arm", "backoff", "suspension", "expiry"} {
		entry := &pb.LogEntry{Op: pb.LogOp_LOG_OP_CLAIM, Id: c.Id, ExpectedRevision: new(c.Revision), ExpectedClaimer: c.ClaimedBy}
		switch step {
		case "create":
			entry.Op = pb.LogOp_LOG_OP_PUT
		case "claim":
			c.ClaimedBy = "node"
		case "report and re-arm":
			c.Watch = &pb.WatchState{Digest: "digest", Observation: "price: £212", Interval: durationpb.New(time.Hour), BaseInterval: durationpb.New(time.Hour)}
			c.DueAt = timestamppb.New(time.Unix(1000, 0))
			c.ClaimedBy = ""
		case "backoff":
			c.Watch.UnchangedRuns = 1
			c.Watch.Interval = durationpb.New(90 * time.Minute)
		case "suspension":
			c.Watch.FailedRuns = 5
			c.Watch.StoppedReason, c.Status = "suspended", "done"
		case "expiry":
			c.Watch.StoppedReason = "expired"
		}
		entry.Payload = &pb.LogEntry_Commitment{Commitment: proto.Clone(c).(*pb.AgentCommitment)}
		log := &raft.Log{Index: uint64(i + 1), Data: mustMarshalEntry(t, entry)}
		before := storeTransactionID(t, s)
		if result := fsm.Apply(log); result != nil {
			t.Fatalf("%s: %v", step, result)
		}
		if commits := storeTransactionID(t, s) - before; commits != 1 || storedLastApplied(t, s) != log.Index {
			t.Fatalf("%s: transactions=%d index=%d", step, commits, storedLastApplied(t, s))
		}
		c.Revision++
		before = storeTransactionID(t, s)
		fsm = NewFSM(s)
		if result := fsm.Apply(log); result != nil || storeTransactionID(t, s) != before {
			t.Fatalf("%s replay wrote again: %v", step, result)
		}
		raw, err := s.Get(BucketCommitments, c.Id)
		if err != nil {
			t.Fatal(err)
		}
		var stored pb.AgentCommitment
		if err := proto.Unmarshal(raw, &stored); err != nil || !proto.Equal(c, &stored) {
			t.Fatalf("%s: state was not preserved: %+v %v", step, &stored, err)
		}
	}
	corruptBucket(t, s, BucketCommitments)
	entry := &pb.LogEntry{Op: pb.LogOp_LOG_OP_CLAIM, Id: c.Id, ExpectedRevision: new(c.Revision), Payload: &pb.LogEntry_Commitment{Commitment: c}}
	err, _ := fsm.Apply(&raft.Log{Index: 7, Data: mustMarshalEntry(t, entry)}).(error)
	requireStorageHalt(t, fsm, 6, err)
}
