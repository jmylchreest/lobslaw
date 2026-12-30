package memory

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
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

func TestLocalOnlyArchiveAndShareGate(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	activateProvenanceContract(t, svc, contractSessionCAS) // 16
	localOnlyRestrictions := &pb.WorkRestrictions{LocalOnly: true}
	scheduleRecord := &pb.ScheduledTaskRecord{Id: "scheduled-1", Name: "test", WorkRestrictions: localOnlyRestrictions}

	// Archive batch with local-only task refused at contract 16.
	payload, err := proto.Marshal(scheduleRecord)
	if err != nil {
		t.Fatal(err)
	}
	archiveBatch := &pb.LogEntry_ArchiveBatch{
		ArchiveBatch: &pb.ArchiveBatch{
			ImportId: "imp-1", BatchId: "batch-1",
			Records: []*pb.ArchiveMutation{{Kind: "scheduled-tasks", Id: "scheduled-1", Payload: payload}},
			Receipt: []byte("receipt-1"),
		},
	}
	entry := &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "archive-batch", Payload: archiveBatch}
	if err := validateContractEntry(entry, dataformat.ContractState{Active: contractSessionCAS}); err == nil {
		t.Fatal("ArchiveBatch with local_only task accepted at contract 16")
	}

	// Share batch with local-only task refused at contract 16.
	shareBatch := &pb.LogEntry_ShareBatch{
		ShareBatch: &pb.ShareBatch{
			ExpectedState: "digest-1",
			Mutations:     []*pb.ShareMutation{{Kind: "scheduled-tasks", Id: "shared-1", Payload: payload}},
		},
	}
	entry = &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "share-batch", Payload: shareBatch}
	if err := validateContractEntry(entry, dataformat.ContractState{Active: contractSessionCAS}); err == nil {
		t.Fatal("ShareBatch with local_only task accepted at contract 16")
	}

	// At contract 17: both are accepted.
	activateProvenanceContract(t, svc, contractLocalOnly) // 17
	if err := validateContractEntry(entry, dataformat.ContractState{Active: contractLocalOnly}); err != nil {
		t.Fatalf("contract 17 refused ShareBatch local_only: %v", err)
	}
	if err := validateContractEntry(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "archive-batch", Payload: archiveBatch}, dataformat.ContractState{Active: contractLocalOnly}); err != nil {
		t.Fatalf("contract 17 refused ArchiveBatch local_only: %v", err)
	}

	// At contract 16: a task without local_only is accepted.
	plainRecord := &pb.ScheduledTaskRecord{Id: "plain-1", Name: "test", WorkRestrictions: &pb.WorkRestrictions{Flagged: true}}
	plainPayload, err := proto.Marshal(plainRecord)
	if err != nil {
		t.Fatal(err)
	}
	plainArchiveBatch := &pb.LogEntry_ArchiveBatch{
		ArchiveBatch: &pb.ArchiveBatch{
			ImportId: "imp-2", BatchId: "batch-2",
			Records: []*pb.ArchiveMutation{{Kind: "scheduled-tasks", Id: "plain-1", Payload: plainPayload}},
			Receipt: []byte("receipt-2"),
		},
	}
	if err := validateContractEntry(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "plain-archive", Payload: plainArchiveBatch}, dataformat.ContractState{Active: contractSessionCAS}); err != nil {
		t.Fatalf("contract 16 refused ArchiveBatch without local_only: %v", err)
	}
}

func TestPrepareWorkAudienceRefusesLocalOnlyBeforeContract17(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)

	localOnlyEntry := &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "routine:local",
		Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: &pb.ScheduledTaskRecord{
			Id: "routine:local", WorkRestrictions: &pb.WorkRestrictions{LocalOnly: true},
		}}}
	ceilingsEntry := &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "routine:ceilings",
		Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: &pb.ScheduledTaskRecord{
			Id: "routine:ceilings", WorkRestrictions: &pb.WorkRestrictions{Flagged: true, Ceilings: []*pb.ToolCeiling{{Allow: []string{"read"}, Sender: "s", Recipient: "r"}}},
		}}}
	localOnlyRaw, err := proto.Marshal(localOnlyEntry)
	if err != nil {
		t.Fatal(err)
	}
	ceilingsRaw, err := proto.Marshal(ceilingsEntry)
	if err != nil {
		t.Fatal(err)
	}
	schedulePayload, err := proto.Marshal(&pb.ScheduledTaskRecord{Id: "sched-1", Name: "task", WorkRestrictions: &pb.WorkRestrictions{LocalOnly: true}})
	if err != nil {
		t.Fatal(err)
	}
	archiveRaw, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "archive-local",
		Payload: &pb.LogEntry_ArchiveBatch{ArchiveBatch: &pb.ArchiveBatch{
			ImportId: "imp-1", BatchId: "batch-1",
			Records: []*pb.ArchiveMutation{{Kind: "scheduled-tasks", Id: "sched-1", Payload: schedulePayload}},
			Receipt: []byte("receipt-1"),
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Subtests share one stack and activate contracts in ascending order; they run sequentially.
	// Below contract 10 the strip would silently drop local-only; the gate must refuse first.
	t.Run("contract 9 refuses local-only", func(t *testing.T) {
		activateProvenanceContract(t, svc, contractExposedActions) // 9
		if _, err := svc.store.prepareWorkAudience(localOnlyRaw); err == nil {
			t.Fatal("contract 9 prepareWorkAudience forwarded local-only work instead of refusing it")
		}
	})

	// Ceilings-only is not local-only: it still passes and keeps the existing strip at 9.
	t.Run("contract 9 keeps stripping ceilings-only work", func(t *testing.T) {
		stripped, err := svc.store.prepareWorkAudience(ceilingsRaw)
		if err != nil {
			t.Fatalf("contract 9 prepareWorkAudience refused ceilings-only work: %v", err)
		}
		var got pb.LogEntry
		if err := proto.Unmarshal(stripped, &got); err != nil {
			t.Fatal(err)
		}
		if fieldAbove(got.ProtoReflect(), contractExposedActions) != 0 {
			t.Fatalf("contract 9 stopped stripping ceilings-only restrictions: %v", &got)
		}
	})

	// At contract 16 the early return used to pass local-only straight to an old leader.
	t.Run("contract 16 refuses local-only", func(t *testing.T) {
		activateProvenanceContract(t, svc, contractSessionCAS) // 16
		_, err := svc.store.prepareWorkAudience(localOnlyRaw)
		if err == nil {
			t.Fatal("contract 16 prepareWorkAudience forwarded local-only work instead of refusing it")
		}
		// The refusal must read as definite: retried writes cannot succeed, so callers must
		// not mistake it for a retryable outage (codes.InvalidArgument keeps forwarding followers in ErrForwardRejected).
		if !errors.Is(err, ErrProposalRefused) || status.Code(err) != codes.InvalidArgument {
			t.Fatalf("contract 16 local-only refusal is not a definite proposal refusal: %v", err)
		}
	})

	// Bytes that fail proto.Unmarshal below contract 17 must read as a definite refusal too,
	// as validateProposal's fast path already did before this gate existed.
	t.Run("contract 16 refuses corrupt entries as definite refusals", func(t *testing.T) {
		_, err := svc.store.prepareWorkAudience([]byte{0xff})
		if err == nil {
			t.Fatal("contract 16 prepareWorkAudience accepted a corrupt entry")
		}
		if !errors.Is(err, ErrProposalRefused) || status.Code(err) != codes.InvalidArgument {
			t.Fatalf("contract 16 corrupt-entry refusal is not a definite proposal refusal: %v", err)
		}
	})

	t.Run("contract 16 refuses archive batch with local-only record", func(t *testing.T) {
		if _, err := svc.store.prepareWorkAudience(archiveRaw); err == nil {
			t.Fatal("contract 16 prepareWorkAudience forwarded an ArchiveBatch carrying local-only work")
		}
	})

	// At contract 17 the entry must pass through untouched by the fast path.
	t.Run("contract 17 passes local-only through unchanged", func(t *testing.T) {
		activateProvenanceContract(t, svc, contractLocalOnly) // 17
		passed, err := svc.store.prepareWorkAudience(localOnlyRaw)
		if err != nil {
			t.Fatalf("contract 17 prepareWorkAudience refused local-only work: %v", err)
		}
		if !bytes.Equal(passed, localOnlyRaw) {
			t.Fatal("contract 17 prepareWorkAudience altered a local-only entry it should pass through")
		}
	})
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

// TestForwardLocalOnlyFromLaggingFollowerIsRetryable covers how a follower that has not
// applied contract 17 yet answers a forwarded local-only write. The answer depends on whether
// this follower is itself mid-upgrade: a follower with a prepared 16→17 transition may yet
// reach contract 17, so it must report a retryable outage and leave the entry unforwarded; a
// follower settled on 16 with no transition toward 17 will never accept the write, so it must
// report the definite proposal refusal instead of looping forever retrying.
func TestForwardLocalOnlyFromLaggingFollowerIsRetryable(t *testing.T) {
	t.Parallel()

	localOnly := &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "routine:lagging",
		Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: &pb.ScheduledTaskRecord{
			Id: "routine:lagging", WorkRestrictions: &pb.WorkRestrictions{LocalOnly: true},
		}}}
	raw, err := proto.Marshal(localOnly)
	if err != nil {
		t.Fatal(err)
	}

	// forwardFollower returns a follower that forwards to a dialer which records any Propose.
	forwardFollower := func(t *testing.T) (*RaftNode, *bool) {
		t.Helper()
		nodes := controlCluster(t)
		follower := nodes[1]
		proposed := false
		follower.SetLeaderDialer(func(context.Context, string) (*grpc.ClientConn, error) {
			intercept := func(_ context.Context, _ string, _ any, _ any, _ *grpc.ClientConn, _ grpc.UnaryInvoker, _ ...grpc.CallOption) error {
				proposed = true
				return status.Error(codes.Unimplemented, "lagging follower must not forward local-only work")
			}
			return grpc.NewClient("passthrough:///lagging-follower", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithUnaryInterceptor(intercept))
		})
		return follower, &proposed
	}

	// A follower with a prepared 16→17 transition is itself moving toward the contract that
	// admits local-only work, so it cannot yet know whether the leader has applied it.
	t.Run("prepared-transition-retries", func(t *testing.T) {
		follower, proposed := forwardFollower(t)
		store := follower.fsm.store
		activateDirect(t, store, contractSessionCAS)
		prepare := &pb.UpgradeCommand{Action: "prepare", TransitionId: "lagging-follower-17", Target: contractLocalOnly,
			ExpectedEpoch: 0, MembershipIndex: 1, MemberIds: []string{"a", "b", "c", "d"}}
		if err := store.applyUpgrade(prepare, 1); err != nil {
			t.Fatal(err)
		}
		state, err := store.ContractState()
		if err != nil {
			t.Fatal(err)
		}
		if state.Active != contractSessionCAS || state.Prepared == nil || state.Prepared.Target != contractLocalOnly {
			t.Fatalf("follower contract state = %+v, want active 16 with prepared 17", state)
		}

		_, err = follower.ApplyOrForward(t.Context(), raw, time.Second)
		if !errors.Is(err, ErrForwardUnavailable) {
			t.Fatalf("prepared follower returned %v for local-only work, want retryable ErrForwardUnavailable", err)
		}
		if errors.Is(err, ErrProposalRefused) {
			t.Fatalf("prepared follower turned contract lag into a definite refusal: %v", err)
		}
		if !errors.Is(err, errLocalOnlyBeforeContract) {
			t.Fatalf("retryable error lost its contract-17 cause: %v", err)
		}
		if *proposed {
			t.Fatal("prepared follower forwarded local-only work to the leader")
		}
	})

	// A follower settled on contract 16 with no transition toward 17 will never accept the
	// write, so it must report the definite proposal refusal, not loop retrying forever.
	t.Run("steady-lagging-follower-refuses-definitely", func(t *testing.T) {
		follower, proposed := forwardFollower(t)
		store := follower.fsm.store
		activateDirect(t, store, contractSessionCAS)
		if state, err := store.ContractState(); err != nil {
			t.Fatal(err)
		} else if state.Active != contractSessionCAS || state.Prepared != nil {
			t.Fatalf("follower contract state = %+v, want active 16 with no prepared transition", state)
		}

		_, err := follower.ApplyOrForward(t.Context(), raw, time.Second)
		if !errors.Is(err, ErrProposalRefused) {
			t.Fatalf("steady lagging follower returned %v for local-only work, want definite ErrProposalRefused", err)
		}
		if errors.Is(err, ErrForwardUnavailable) {
			t.Fatalf("steady lagging follower reported a retryable outage for a contract it will never reach: %v", err)
		}
		if !errors.Is(err, errLocalOnlyBeforeContract) {
			t.Fatalf("refusal lost its contract-17 cause: %v", err)
		}
		if *proposed {
			t.Fatal("steady lagging follower forwarded local-only work to the leader")
		}
	})
}

// SessionRecord.local_only needs contract 19 on every write path, and producers refuse rather than strip it.
func TestSessionLocalOnlyContractGates(t *testing.T) {
	t.Parallel()

	msg := pb.File_lobslaw_v1_lobslaw_proto.Messages().ByName("SessionRecord")
	if msg == nil {
		t.Fatal("SessionRecord message not found")
	}
	field := msg.Fields().ByName("local_only")
	if field == nil {
		t.Fatal("SessionRecord.local_only field not found")
	}
	if c := fieldContract(field); c != contractSessionFloor {
		t.Fatalf("SessionRecord.local_only contract = %d, want %d", c, contractSessionFloor)
	}

	record := &pb.SessionRecord{
		Id:        "test-session",
		Channel:   "test",
		ChannelId: "chan-1",
		LocalOnly: true,
	}
	if !containsLocalOnly(record.ProtoReflect(), 0) {
		t.Fatal("containsLocalOnly failed to detect SessionRecord.LocalOnly")
	}

	recordNoLocalOnly := &pb.SessionRecord{
		Id:        "test-session",
		Channel:   "test",
		ChannelId: "chan-1",
	}
	if containsLocalOnly(recordNoLocalOnly.ProtoReflect(), 0) {
		t.Fatal("containsLocalOnly false positive on SessionRecord without LocalOnly")
	}

	svc := newTestServiceStack(t)

	activateProvenanceContract(t, svc, contractSessionCAS)

	directLocalOnly := &pb.LogEntry{
		Op: pb.LogOp_LOG_OP_PUT,
		Id: "session:chan-1:test-session",
		Payload: &pb.LogEntry_SessionAppend{
			SessionAppend: &pb.SessionAppendRecord{
				Session: &pb.SessionRecord{
					Id:        "chan-1:test-session",
					Channel:   "test",
					ChannelId: "chan-1",
					LocalOnly: true,
				},
				Messages: []*pb.SessionMessage{
					{Role: "user", Content: "test"},
				},
			},
		},
	}

	err := validateContractEntry(directLocalOnly, dataformat.ContractState{Active: contractSessionCAS})
	if err == nil {
		t.Fatal("contract 16 accepted SessionRecord with LocalOnly in SessionAppend")
	}
	directRecord := &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: record.GetId(), Payload: &pb.LogEntry_Session{Session: record}}
	if err := validateContractEntry(directRecord, dataformat.ContractState{Active: contractSessionCAS}); err == nil {
		t.Fatal("contract 16 accepted a direct SessionRecord with LocalOnly")
	}

	archivePayload, err := proto.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	archiveBatch := &pb.LogEntry{
		Op: pb.LogOp_LOG_OP_PUT,
		Id: "archive-test",
		Payload: &pb.LogEntry_ArchiveBatch{
			ArchiveBatch: &pb.ArchiveBatch{
				ImportId: "imp-1",
				BatchId:  "batch-1",
				Records: []*pb.ArchiveMutation{
					{
						Kind:    "sessions",
						Id:      "chan-1:test-session",
						Payload: archivePayload,
					},
				},
				Receipt: []byte("receipt-1"),
			},
		},
	}

	err = validateContractEntry(archiveBatch, dataformat.ContractState{Active: contractSessionCAS})
	if err == nil {
		t.Fatal("contract 16 accepted ArchiveBatch with local_only session")
	}

	shareBatch := &pb.LogEntry{
		Op: pb.LogOp_LOG_OP_PUT,
		Id: "share-test",
		Payload: &pb.LogEntry_ShareBatch{
			ShareBatch: &pb.ShareBatch{
				ExpectedState: "digest-1",
				Mutations: []*pb.ShareMutation{
					{
						Kind:    "sessions",
						Id:      "chan-1:test-session",
						Payload: archivePayload,
					},
				},
			},
		},
	}

	err = validateContractEntry(shareBatch, dataformat.ContractState{Active: contractSessionCAS})
	if err == nil {
		t.Fatal("contract 16 accepted ShareBatch with local_only session")
	}

	marshalRaw, err := proto.Marshal(directLocalOnly)
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.store.prepareWorkAudience(marshalRaw)
	if err == nil {
		t.Fatal("contract 16 prepareWorkAudience accepted local_only session instead of refusing")
	}

	activateProvenanceContract(t, svc, contractSessionFloor)

	if err := validateContractEntry(directRecord, dataformat.ContractState{Active: contractSessionFloor}); err != nil {
		t.Fatalf("contract 19 refused a direct SessionRecord with LocalOnly: %v", err)
	}
	if err := validateContractEntry(directLocalOnly, dataformat.ContractState{Active: contractSessionFloor}); err != nil {
		t.Fatalf("contract 19 refused SessionRecord with LocalOnly: %v", err)
	}
	if err := validateContractEntry(archiveBatch, dataformat.ContractState{Active: contractSessionFloor}); err != nil {
		t.Fatalf("contract 19 refused ArchiveBatch with local_only session: %v", err)
	}
	if err := validateContractEntry(shareBatch, dataformat.ContractState{Active: contractSessionFloor}); err != nil {
		t.Fatalf("contract 19 refused ShareBatch with local_only session: %v", err)
	}

	passed, err := svc.store.prepareWorkAudience(marshalRaw)
	if err != nil {
		t.Fatalf("contract 19 prepareWorkAudience refused local_only session: %v", err)
	}
	var got pb.LogEntry
	if err := proto.Unmarshal(passed, &got); err != nil {
		t.Fatal(err)
	}
	sessionAppend := got.GetSessionAppend()
	if sessionAppend == nil || sessionAppend.GetSession() == nil {
		t.Fatal("contract 19 prepareWorkAudience stripped the session append")
	}
	if !sessionAppend.GetSession().GetLocalOnly() {
		t.Fatal("contract 19 prepareWorkAudience stripped local_only flag")
	}
}
