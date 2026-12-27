package memory

import (
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/jmylchreest/lobslaw/internal/dataformat"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestWorkRestrictionsContractWrites(t *testing.T) {
	t.Parallel()
	messages := pb.File_lobslaw_v1_lobslaw_proto.Messages()
	for i := 0; i < messages.Len(); i++ {
		fields := messages.Get(i).Fields()
		for _, name := range []protoreflect.Name{"work_restrictions", "message_ceilings"} {
			if field := fields.ByName(name); field != nil && fieldContract(field) != 10 {
				t.Fatalf("ungated contract-10 field: %s", field.FullName())
			}
		}
	}
	svc := newTestServiceStack(t)
	activateProvenanceContract(t, svc, 9)
	restrictions := &pb.WorkRestrictions{Flagged: true, Ceilings: []*pb.ToolCeiling{{Allow: []string{"read_file"}, Sender: "reader", Recipient: "worker"}}}
	entries := []*pb.LogEntry{
		{Op: pb.LogOp_LOG_OP_PUT, Id: "reader", Payload: &pb.LogEntry_Bot{Bot: &pb.BotRecord{Id: "reader", Owner: "user:alice", MessageCeilings: map[string]*pb.ToolCeiling{"worker": {Allow: []string{"read_file"}}}}}},
		{Op: pb.LogOp_LOG_OP_PUT, Id: "routine", Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: &pb.ScheduledTaskRecord{Id: "routine", WorkRestrictions: restrictions}}},
		{Op: pb.LogOp_LOG_OP_PUT, Id: "commitment", Payload: &pb.LogEntry_Commitment{Commitment: &pb.AgentCommitment{Id: "commitment", WorkRestrictions: restrictions}}},
		{Op: pb.LogOp_LOG_OP_PUT, Id: "worker:item", Payload: &pb.LogEntry_BotInbox{BotInbox: &pb.BotInboxItem{Id: "item", Recipient: "worker", WorkRestrictions: restrictions}}},
	}
	for _, active := range []uint32{9, 10} {
		if active == 10 {
			activateProvenanceContract(t, svc, 10)
		}
		for _, entry := range entries {
			if err := validateContractEntry(entry, dataformat.ContractState{Active: active}); (err == nil) != (active == 10) {
				t.Fatalf("strict contract %d: %v", active, err)
			}
			raw, err := proto.Marshal(entry)
			if err != nil {
				t.Fatal(err)
			}
			prepared, err := svc.store.prepareWorkAudience(raw)
			if err != nil {
				t.Fatal(err)
			}
			var got pb.LogEntry
			if err := proto.Unmarshal(prepared, &got); err != nil {
				t.Fatal(err)
			}
			if (fieldAbove(got.ProtoReflect(), 9) != 0) != (active == 10) {
				t.Fatalf("contract %d failed to clear or retain metadata: %v", active, &got)
			}
			if err := svc.applyEntry(t.Context(), entry); err != nil {
				t.Fatalf("ordinary write rejected below activation: %v", err)
			}
			var bucket string
			var stored proto.Message
			switch p := entry.Payload.(type) {
			case *pb.LogEntry_Bot:
				bucket, stored = BucketBots, new(pb.BotRecord)
			case *pb.LogEntry_ScheduledTask:
				bucket, stored = BucketScheduledTasks, new(pb.ScheduledTaskRecord)
			case *pb.LogEntry_Commitment:
				bucket, stored = BucketCommitments, new(pb.AgentCommitment)
			case *pb.LogEntry_BotInbox:
				bucket, stored = BucketBotInbox, new(pb.BotInboxItem)
			default:
				t.Fatalf("unhandled payload %T", p)
			}
			persisted, err := svc.store.Get(bucket, entry.Id)
			if err != nil {
				t.Fatal(err)
			}
			if err := proto.Unmarshal(persisted, stored); err != nil {
				t.Fatal(err)
			}
			if (fieldAbove(stored.ProtoReflect(), 9) != 0) != (active == 10) {
				t.Fatalf("contract %d stored unsupported fields or dropped restrictions: %v", active, stored)
			}
		}
	}
	if step, _ := (dataformat.ContractState{Active: 9}).AutomaticStep(); step.Target != 0 {
		t.Fatal("contract 10 must be manual")
	}
}

func TestLocalOnlyContractGatesField(t *testing.T) {
	t.Parallel()
	// fieldContract must gate local_only at 17 and keep work_restrictions at 10.
	msg := pb.File_lobslaw_v1_lobslaw_proto.Messages().ByName("WorkRestrictions")
	if msg == nil {
		t.Fatal("WorkRestrictions message not found")
	}
	if f := msg.Fields().ByName("local_only"); f == nil || fieldContract(f) != contractLocalOnly {
		t.Fatalf("WorkRestrictions.local_only contract = %d, want %d", f, contractLocalOnly)
	}
	task := pb.File_lobslaw_v1_lobslaw_proto.Messages().ByName("ScheduledTaskRecord")
	if task == nil {
		t.Fatal("ScheduledTaskRecord message not found")
	}
	if f := task.Fields().ByName("work_restrictions"); f == nil || fieldContract(f) != contractWorkRestrictions {
		t.Fatalf("ScheduledTaskRecord.work_restrictions contract = %d, want %d", f, contractWorkRestrictions)
	}

	svc := newTestServiceStack(t)
	activateProvenanceContract(t, svc, contractSessionCAS) // 16

	// At contract 16: local_only is refused; ceilings-only is still accepted.
	for _, tc := range []struct {
		name         string
		restrictions *pb.WorkRestrictions
		expectReject bool
	}{
		{"local-only-only", &pb.WorkRestrictions{LocalOnly: true}, true},
		{"ceilings-only", &pb.WorkRestrictions{Ceilings: []*pb.ToolCeiling{{Allow: []string{"read"}, Sender: "s", Recipient: "r"}}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "routine:" + tc.name,
				Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: &pb.ScheduledTaskRecord{
					Id: "routine:" + tc.name, WorkRestrictions: tc.restrictions,
				}}}
			err := validateContractEntry(entry, dataformat.ContractState{Active: contractSessionCAS})
			if (err != nil) != tc.expectReject {
				t.Fatalf("active=16 reject=%v want=%v: %v", err != nil, tc.expectReject, err)
			}
		})
	}

	// At contract 17: local_only is accepted.
	activateProvenanceContract(t, svc, contractLocalOnly) // 17
	entry := &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "routine:local-only-only",
		Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: &pb.ScheduledTaskRecord{
			Id: "routine:local-only-only", WorkRestrictions: &pb.WorkRestrictions{LocalOnly: true},
		}}}
	if err := validateContractEntry(entry, dataformat.ContractState{Active: contractLocalOnly}); err != nil {
		t.Fatalf("contract 17 refused local_only: %v", err)
	}
	// Contract 17 must be manual (no automatic step from 16).
	if step, _ := (dataformat.ContractState{Active: contractSessionCAS}).AutomaticStep(); step.Target != 0 {
		t.Fatal("contract 17 must be manual")
	}
}

func TestInboxReportsWhetherPostedCeilingsAreKept(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	inbox := NewInboxService(svc.raft, svc.store, 0)
	restrictions := &pb.WorkRestrictions{Ceilings: []*pb.ToolCeiling{{Allow: []string{"read"}, Sender: "source", Recipient: "worker"}}}
	for _, active := range []uint32{9, 10} {
		activateProvenanceContract(t, svc, active)
		if inbox.WorkRestrictionsActive() != (active == 10) {
			t.Fatalf("contract %d: WorkRestrictionsActive = %v", active, inbox.WorkRestrictionsActive())
		}
		posted, err := inbox.Post(t.Context(), &pb.BotInboxItem{Recipient: "worker", Sender: "source", Body: "work", WorkRestrictions: restrictions})
		if err != nil {
			t.Fatal(err)
		}
		stored, err := inbox.Get(t.Context(), "worker", posted.GetId())
		if err != nil {
			t.Fatal(err)
		}
		// The tools refuse a narrowed handoff exactly when this would lose its ceiling.
		if kept := len(stored.GetWorkRestrictions().GetCeilings()) == 1; kept != inbox.WorkRestrictionsActive() {
			t.Fatalf("contract %d: stored ceilings %d, but WorkRestrictionsActive = %v", active, len(stored.GetWorkRestrictions().GetCeilings()), inbox.WorkRestrictionsActive())
		}
	}
}
