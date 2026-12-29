package memory

import (
	"errors"
	"testing"

	"github.com/hashicorp/raft"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/dataformat"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestStoredRoutingFloorContract(t *testing.T) {
	t.Parallel()
	for _, floor := range []string{"", "local"} {
		continuation := &pb.Continuation{RoutingMinTrustTier: floor}
		record := &pb.SessionRecord{Id: "session", RoutingFloor: floor}
		entries := []*pb.LogEntry{
			{Op: pb.LogOp_LOG_OP_PUT, Id: "session", Payload: &pb.LogEntry_Session{Session: record}},
			{Op: pb.LogOp_LOG_OP_PUT, Id: "session", Payload: &pb.LogEntry_SessionAppend{SessionAppend: &pb.SessionAppendRecord{Session: record}}},
			{Op: pb.LogOp_LOG_OP_PUT, Id: "prompt", Payload: &pb.LogEntry_Prompt{Prompt: &pb.PromptRecord{Id: "prompt", Continuation: continuation}}},
			{Op: pb.LogOp_LOG_OP_PUT, Id: "task", Payload: &pb.LogEntry_TaskApproval{TaskApproval: &pb.TaskApprovalRecord{Id: "task", Continuation: continuation}}},
		}
		for _, entry := range entries {
			for _, active := range []uint32{contractLocalOnly - 1, contractLocalOnly} {
				err := validateContractEntry(entry, dataformat.ContractState{Active: active})
				if (err != nil) != (floor != "" && active < contractLocalOnly) {
					t.Errorf("floor=%q contract=%d: %v", floor, active, err)
				}
			}
			if floor == "" {
				continue
			}
			raw, err := proto.Marshal(entry)
			if err != nil {
				t.Fatal(err)
			}
			if above := fieldAbove(entry.ProtoReflect(), contractLocalOnly-1); above != contractLocalOnly {
				t.Fatalf("field contract walker lost routing floor: %d", above)
			}
			store := newContractOutboxStore(t, contractLocalOnly-1)
			if _, err := store.prepareWorkAudience(raw); !errors.Is(err, errLocalOnlyBeforeContract) {
				t.Fatalf("proposal preparation did not refuse before forwarding: %v", err)
			}
			fsm := NewFSM(store)
			if result := fsm.Apply(&raft.Log{Index: 1, Data: raw}); result == nil || !errors.Is(fsm.Failure(), ErrFSMUnsupported) {
				t.Fatal("FSM accepted content whose routing floor it cannot preserve")
			}
		}
	}
}
