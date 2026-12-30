package memory

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/grpc"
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
					var refusal localOnlyContractError
					if !errors.As(err, &refusal) || refusal.required != contractSessionFloor {
						t.Errorf("%T proposal lost required contract 19: %v", entry.Payload, err)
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

func TestForwardRequiredContract(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name     string
		active   uint32
		prepared uint32
		work     bool
		want     error
	}{
		{"session-floor-steady-17", contractLocalOnly, 0, false, ErrProposalRefused},
		{"session-floor-prepared-18", contractLocalOnly, contractHearthLocalOnly, false, ErrProposalRefused},
		{"session-floor-prepared-19", contractHearthLocalOnly, contractSessionFloor, false, ErrForwardUnavailable},
		{"work-local-only-prepared-17", contractSessionCAS, contractLocalOnly, true, ErrForwardUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			follower := controlCluster(t)[1]
			store := follower.fsm.store
			activateDirect(t, store, test.active)
			if test.prepared != 0 {
				prepare := &pb.UpgradeCommand{Action: "prepare", TransitionId: test.name, Target: test.prepared,
					ExpectedEpoch: 0, MembershipIndex: 1, MemberIds: []string{"a", "b", "c", "d"}}
				if err := store.applyUpgrade(prepare, 1); err != nil {
					t.Fatal(err)
				}
			}
			follower.SetLeaderDialer(func(context.Context, string) (*grpc.ClientConn, error) {
				t.Error("contract-refused write must not dial the leader")
				return nil, errors.New("unexpected leader dial")
			})
			entry := &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "session",
				Payload: &pb.LogEntry_Session{Session: &pb.SessionRecord{Id: "session", RoutingFloor: "local"}}}
			required := contractSessionFloor
			if test.work {
				entry.Payload = &pb.LogEntry_ScheduledTask{ScheduledTask: &pb.ScheduledTaskRecord{
					Id: "routine", WorkRestrictions: &pb.WorkRestrictions{LocalOnly: true},
				}}
				required = contractLocalOnly
			}
			raw, err := proto.Marshal(entry)
			if err != nil {
				t.Fatal(err)
			}
			if follower.IsLeader() || follower.LeaderAddress() == "" {
				t.Fatal("test node must be a follower with a known leader")
			}
			_, err = follower.ApplyOrForward(t.Context(), raw, time.Second)
			if !errors.Is(err, test.want) {
				t.Fatalf("ApplyOrForward = %v, want %v", err, test.want)
			}
			if errors.Is(err, ErrProposalRefused) == errors.Is(err, ErrForwardUnavailable) {
				t.Fatalf("refusal and retryable outage must be mutually exclusive: %v", err)
			}
			var refusal localOnlyContractError
			if !errors.As(err, &refusal) || refusal.required != required || !errors.Is(err, errLocalOnlyBeforeContract) {
				t.Fatalf("ApplyOrForward lost required contract %d: %v", required, err)
			}
		})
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
