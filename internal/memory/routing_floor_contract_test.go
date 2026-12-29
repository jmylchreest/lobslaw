package memory

import (
	"errors"
	"fmt"
	"testing"

	"github.com/hashicorp/raft"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/jmylchreest/lobslaw/internal/dataformat"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestStoredRoutingFloorContract(t *testing.T) {
	t.Parallel()
	for _, stamp := range []string{"empty", "local_only", "routing_floor", "continuation_floor"} {
		for _, active := range []uint32{contractSessionCAS, contractLocalOnly, contractHearthLocalOnly, contractSessionFloor} {
			t.Run(fmt.Sprintf("%s/active-%d", stamp, active), func(t *testing.T) {
				record := &pb.SessionRecord{Id: "session", LocalOnly: stamp == "local_only"}
				continuation := &pb.Continuation{}
				if stamp == "routing_floor" {
					record.RoutingFloor = "local"
				}
				if stamp == "continuation_floor" {
					continuation.RoutingMinTrustTier = "local"
				}
				entries := []*pb.LogEntry{
					{Op: pb.LogOp_LOG_OP_PUT, Id: "session", Payload: &pb.LogEntry_Session{Session: record}},
					{Op: pb.LogOp_LOG_OP_PUT, Id: "session", Payload: &pb.LogEntry_SessionAppend{SessionAppend: &pb.SessionAppendRecord{Session: record}}},
					{Op: pb.LogOp_LOG_OP_PUT, Id: "prompt", Payload: &pb.LogEntry_Prompt{Prompt: &pb.PromptRecord{Id: "prompt", Continuation: continuation}}},
					{Op: pb.LogOp_LOG_OP_PUT, Id: "task", Payload: &pb.LogEntry_TaskApproval{TaskApproval: &pb.TaskApprovalRecord{Id: "task", Continuation: continuation}}},
				}
				rawRecord, err := proto.Marshal(record)
				if err != nil {
					t.Fatal(err)
				}
				entries = append(entries,
					&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_ArchiveBatch{ArchiveBatch: &pb.ArchiveBatch{Records: []*pb.ArchiveMutation{{Kind: "sessions", Id: record.Id, Payload: rawRecord}}}}},
					&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_ShareBatch{ShareBatch: &pb.ShareBatch{Mutations: []*pb.ShareMutation{{Kind: "sessions", Id: record.Id, Payload: rawRecord}}}}})
				for _, entry := range entries {
					isContinuation := entry.GetPrompt() != nil || entry.GetTaskApproval() != nil
					stamped := stamp != "empty" && isContinuation == (stamp == "continuation_floor")
					refused := stamped && active < contractSessionFloor
					err := validateContractEntry(entry, dataformat.ContractState{Active: active})
					if errors.Is(err, errLocalOnlyBeforeContract) != refused || (err != nil) != refused {
						t.Errorf("%T validation: refused=%v, got %v", entry.Payload, refused, err)
					}
					raw, err := proto.Marshal(entry)
					if err != nil {
						t.Fatal(err)
					}
					store := newContractOutboxStore(t, active)
					passed, err := store.prepareWorkAudience(raw)
					if errors.Is(err, errLocalOnlyBeforeContract) != refused || (err != nil) != refused {
						t.Errorf("%T proposal: refused=%v, got %v", entry.Payload, refused, err)
					}
					if !refused && string(passed) != string(raw) {
						t.Errorf("%T proposal stripped supported metadata", entry.Payload)
					}
					if !refused {
						continue
					}
					if above := fieldAbove(entry.ProtoReflect(), active); entry.GetArchiveBatch() == nil && entry.GetShareBatch() == nil && above != contractSessionFloor {
						t.Errorf("field contract walker lost execution floor: %d", above)
					}
					fsm := NewFSM(store)
					if result := fsm.Apply(&raft.Log{Index: 1, Data: raw}); result == nil || !errors.Is(fsm.Failure(), ErrFSMUnsupported) {
						t.Error("FSM accepted content whose execution floor it cannot preserve")
					}
				}
			})
		}
	}
}

func TestSessionFloorFieldContracts(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		message proto.Message
		field   protoreflect.FieldNumber
	}{{&pb.SessionRecord{}, 15}, {&pb.SessionRecord{}, 16}, {&pb.Continuation{}, 22}, {&pb.RunTurnRequest{}, 23}, {&pb.RunTurnResponse{}, 18}} {
		field := test.message.ProtoReflect().Descriptor().Fields().ByNumber(test.field)
		if field == nil {
			t.Fatalf("%T field %d missing", test.message, test.field)
		}
		if got := fieldContract(field); got != contractSessionFloor {
			t.Errorf("%s contract=%d, want %d", field.FullName(), got, contractSessionFloor)
		}
	}
}
