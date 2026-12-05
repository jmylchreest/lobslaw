package memory

import (
	"context"
	"fmt"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/dataformat"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestConnectorProvenanceEpisodicBoundary(t *testing.T) {
	t.Parallel()
	for _, value := range []pb.ConnectorProvenance{turn.ProvenanceClean, turn.ProvenanceUnknown, turn.ProvenanceDerived} {
		t.Run(value.String(), func(t *testing.T) {
			log := &fakeApplier{}
			ingester, err := NewEpisodicIngester(log, 0, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := ingester.IngestTurn(t.Context(), EpisodicTurn{ConnectorProvenance: value, Owner: "user:alice", UserMessage: "question", AssistReply: "private derived answer"}); err != nil {
				t.Fatal(err)
			}
			if (len(log.entries) == 1) != (value != turn.ProvenanceDerived) {
				t.Fatalf("ingested %d records for %v", len(log.entries), value)
			}
			if value != turn.ProvenanceDerived && log.entries[0].GetEpisodicRecord().ConnectorProvenance != value {
				t.Fatal("ingest lost provenance")
			}
			log.entries = nil
			if err := ingester.IngestTurn(t.Context(), EpisodicTurn{ConnectorProvenance: value, Owner: "user:alice", Via: []string{"github_file"}, AssistReply: "answer"}); err != nil {
				t.Fatal(err)
			}
			if len(log.entries) != 0 {
				t.Fatal("direct tool-name defence was lost")
			}
		})
	}
}

func TestConnectorProvenanceDreamBoundaries(t *testing.T) {
	t.Parallel()
	store, _ := newTestStore(t)
	now := fixedNow()
	for _, value := range []pb.ConnectorProvenance{turn.ProvenanceClean, turn.ProvenanceUnknown, turn.ProvenanceDerived} {
		for i := range 2 {
			id := fmt.Sprintf("%s-%d", value, i)
			for bucket, record := range map[string]proto.Message{
				BucketEpisodicRecords: &pb.EpisodicRecord{Id: id, Owner: "user:alice", ConnectorProvenance: value, Importance: 8, Timestamp: timestamppb.New(now)},
				BucketVectorRecords:   &pb.VectorRecord{Id: id, Owner: "user:alice", ConnectorProvenance: value, Embedding: []float32{1, 0}, Retention: pb.Retention_RETENTION_LONG_TERM},
			} {
				raw, err := proto.Marshal(record)
				if err != nil {
					t.Fatal(err)
				}
				if err := store.Put(bucket, id, raw); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	for _, name := range []string{"calendar_events", "github_file"} {
		raw, err := proto.Marshal(&pb.EpisodicRecord{Id: name, Via: []string{name}, Importance: 8, Timestamp: timestamppb.New(now)})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Put(BucketEpisodicRecords, name, raw); err != nil {
			t.Fatal(err)
		}
	}
	dream := NewDreamRunner(nil, store, nil, DreamConfig{}, nil)
	candidates, err := dream.scoreAll(now)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 4 {
		t.Fatalf("dream selected %d candidates, want the clean and legacy controls", len(candidates))
	}
	for _, candidate := range candidates {
		if candidate.record.ConnectorProvenance == turn.ProvenanceDerived || len(candidate.record.Via) != 0 {
			t.Fatal("dream selected connector content")
		}
	}
	clusters, err := findClusters(store, clusterQuery{cleanOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(clusters) != 1 || len(clusters[0].Records) != 4 {
		t.Fatalf("merge selected %v", clusters)
	}
	for _, record := range clusters[0].Records {
		if record.ConnectorProvenance == turn.ProvenanceDerived {
			t.Fatal("merge admitted private content")
		}
	}
}

func activateProvenanceContract(t *testing.T, svc *Service, target uint32) {
	t.Helper()
	state, err := svc.store.ContractState()
	if err != nil {
		t.Fatal(err)
	}
	for next := state.Active + 1; next <= target; next++ {
		activateOutboxServiceContract(t, svc, next)
	}
}

func TestConnectorProvenanceCommitmentDigestion(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	activateProvenanceContract(t, svc, 7)
	now := fixedNow()
	for _, value := range []pb.ConnectorProvenance{turn.ProvenanceClean, turn.ProvenanceUnknown, turn.ProvenanceDerived} {
		record := &pb.AgentCommitment{Id: value.String(), Owner: "user:alice", ConnectorProvenance: value, Status: "done", DueAt: timestamppb.New(now.Add(-48 * time.Hour)), Reason: value.String()}
		raw, err := proto.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.store.Put(BucketCommitments, record.Id, raw); err != nil {
			t.Fatal(err)
		}
	}
	dream := NewDreamRunner(svc.raft, svc.store, nil, DreamConfig{}, nil)
	digested, _, err := dream.digestCommitments(now)
	if err != nil {
		t.Fatal(err)
	}
	if digested != 2 {
		t.Fatalf("digested %d commitments, want the clean and legacy controls", digested)
	}
	if _, err := svc.store.Get(BucketCommitments, turn.ProvenanceDerived.String()); err != nil {
		t.Fatalf("derived commitment was digested: %v", err)
	}
}

func TestConnectorProvenanceSessionTrimAndSummary(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	activateProvenanceContract(t, svc, 7)
	sessions := NewSessionService(svc.raft, svc.store, SessionConfig{MaxMessages: 1})
	for _, value := range []pb.ConnectorProvenance{turn.ProvenanceClean, turn.ProvenanceUnknown, turn.ProvenanceDerived} {
		t.Run(value.String(), func(t *testing.T) {
			ref := SessionRef{Channel: "rest", ChannelID: value.String()}
			if _, err := sessions.Append(t.Context(), ref, "origin", []TranscriptMessage{{Role: "assistant", Content: "source content", ConnectorProvenance: value}}); err != nil {
				t.Fatal(err)
			}
			if _, err := sessions.Append(t.Context(), ref, "later", []TranscriptMessage{{Role: "assistant", Content: "later content", ConnectorProvenance: turn.ProvenanceClean}}); err != nil {
				t.Fatal(err)
			}
			if err := sessions.PutSummary(t.Context(), ref, "summary content", 2, value, false); err != nil {
				t.Fatal(err)
			}
			transcript, err := sessions.LoadTranscript(t.Context(), ref)
			if err != nil {
				t.Fatal(err)
			}
			if transcript.ConnectorProvenance != value {
				t.Fatalf("trim lost provenance: %v", transcript)
			}
			if transcript.Summary != "summary content" || transcript.SummaryThroughSeq != 2 {
				t.Fatalf("summary was not stored: %v", transcript)
			}
		})
	}
}

func TestConnectorProvenanceSummaryIncludesFoldedOrigin(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	activateProvenanceContract(t, svc, 7)
	sessions := NewSessionService(svc.raft, svc.store, SessionConfig{})
	ref := SessionRef{Channel: "rest", ChannelID: "folded-origin"}
	if _, err := sessions.Append(t.Context(), ref, "clean", []TranscriptMessage{{Role: "assistant", Content: "clean tail", ConnectorProvenance: turn.ProvenanceClean}}); err != nil {
		t.Fatal(err)
	}
	if err := sessions.PutSummary(t.Context(), ref, "connector summary", 1, turn.ProvenanceDerived, false); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.Append(t.Context(), ref, "later", []TranscriptMessage{{Role: "assistant", Content: "later clean tail", ConnectorProvenance: turn.ProvenanceClean}}); err != nil {
		t.Fatal(err)
	}
	transcript, err := sessions.LoadTranscript(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if transcript.Summary != "connector summary" || transcript.ConnectorProvenance != turn.ProvenanceDerived {
		t.Fatalf("summary origin was cleared: %v", transcript)
	}
}

func TestConnectorProvenanceContractWrites(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	activateProvenanceContract(t, svc, 6)
	for _, active := range []uint32{6, 7} {
		if active == 7 {
			activateProvenanceContract(t, svc, active)
		}
		entries := []*pb.LogEntry{
			{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: &pb.ScheduledTaskRecord{Id: "routine", SharedConversation: new(false), ConnectorProvenance: turn.ProvenanceDerived}}},
			{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_Prompt{Prompt: &pb.PromptRecord{Id: "prompt", Continuation: &pb.Continuation{ConnectorProvenance: turn.ProvenanceDerived, SharedConversation: new(false), Messages: []*pb.SessionMessage{{ConnectorProvenance: turn.ProvenanceDerived}}}}}},
			{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_TaskApproval{TaskApproval: &pb.TaskApprovalRecord{Id: "task", ConnectorProvenance: turn.ProvenanceDerived, Transcript: []*pb.SessionMessage{{ConnectorProvenance: turn.ProvenanceDerived}}}}},
			{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_SessionAppend{SessionAppend: &pb.SessionAppendRecord{Session: &pb.SessionRecord{Id: "rest:chat", ConnectorProvenance: turn.ProvenanceDerived}, Messages: []*pb.SessionMessage{{SessionId: "rest:chat", Seq: 1, ConnectorProvenance: turn.ProvenanceDerived}}}}},
		}
		for _, entry := range entries {
			switch payload := entry.Payload.(type) {
			case *pb.LogEntry_ScheduledTask:
				entry.Id = payload.ScheduledTask.Id
			case *pb.LogEntry_Prompt:
				entry.Id = payload.Prompt.Id
			case *pb.LogEntry_TaskApproval:
				entry.Id = payload.TaskApproval.Id
			}
			raw, err := proto.Marshal(entry)
			if err != nil {
				t.Fatal(err)
			}
			if active == 6 && validateContractEntry(entry, dataformat.ContractState{Active: active}) == nil {
				t.Fatal("strict gate admitted contract-7 fields")
			}
			prepared, err := svc.store.prepareWorkAudience(raw)
			if err != nil {
				t.Fatal(err)
			}
			var got pb.LogEntry
			if err := proto.Unmarshal(prepared, &got); err != nil {
				t.Fatal(err)
			}
			if above := fieldAbove(got.ProtoReflect(), active); above != 0 {
				t.Fatalf("unsupported contract %d after preparation", above)
			}
			if active == 7 && !proto.Equal(entry, &got) {
				t.Fatal("active fields were cleared")
			}
			if err := svc.applyEntry(t.Context(), entry); err != nil {
				t.Fatalf("ordinary contract-%d write failed: %v", active, err)
			}
		}
		var record pb.ScheduledTaskRecord
		raw, err := svc.store.Get(BucketScheduledTasks, "routine")
		if err != nil {
			t.Fatal(err)
		}
		if err := proto.Unmarshal(raw, &record); err != nil {
			t.Fatal(err)
		}
		want := turn.ProvenanceUnknown
		if active == 7 {
			want = turn.ProvenanceDerived
		}
		if record.ConnectorProvenance != want || record.SharedConversation == nil {
			t.Fatalf("wrong persisted contract-%d state: %v", active, &record)
		}
	}
}

func TestConnectorProvenanceAllSchemaFieldsRequireSeven(t *testing.T) {
	t.Parallel()
	messages := pb.File_lobslaw_v1_lobslaw_proto.Messages()
	found := 0
	for i := 0; i < messages.Len(); i++ {
		message := messages.Get(i)
		field := message.Fields().ByName(protoreflect.Name("connector_provenance"))
		if field == nil {
			continue
		}
		found++
		if fieldContract(field) != 7 {
			t.Fatalf("%s not gated by contract 7", field.FullName())
		}
	}
	if found != 13 {
		t.Fatalf("checked %d provenance fields, want 13", found)
	}
}

func TestConnectorProvenanceTaskCheckpointAndOutcome(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	activateProvenanceContract(t, svc, 7)
	tasks, err := NewTaskApprovalStore(svc.raft, svc.store)
	if err != nil {
		t.Fatal(err)
	}
	inbox := NewInboxService(svc.raft, svc.store, 0)
	for _, value := range []pb.ConnectorProvenance{turn.ProvenanceClean, turn.ProvenanceUnknown, turn.ProvenanceDerived} {
		t.Run(value.String(), func(t *testing.T) {
			task := createTask(t, tasks, "")
			seeded := cloneTask(task)
			seeded.ConnectorProvenance = turn.ProvenanceClean
			if err := tasks.write(t.Context(), task, seeded); err != nil {
				t.Fatal(err)
			}
			task, err = tasks.load(task.Id, task.Owner)
			if err != nil {
				t.Fatal(err)
			}
			paused, err := tasks.PauseTaskApproval(t.Context(), &pb.PauseTaskApprovalRequest{Id: task.Id, Owner: task.Owner, Actor: task.Actor, Revision: task.Revision, ClaimToken: task.ClaimedBy, TurnId: "turn", Operation: &pb.TaskOperation{CallId: "call", ToolName: "echo", Action: "tool:exec", Resource: "echo", Labels: []string{"reads"}}, Continuation: &pb.Continuation{ConnectorProvenance: value, Messages: []*pb.SessionMessage{{Role: "tool", ConnectorProvenance: value, PreparedToolCall: &pb.PreparedToolCall{CallId: "call", ToolName: "echo", TurnId: "turn"}}}}})
			if err != nil {
				t.Fatal(err)
			}
			if paused.Record.ConnectorProvenance != value {
				t.Fatal("pause dropped provenance")
			}
			claimed := claimApprovalTask(t, tasks, approveTask(t, tasks, paused.Record))
			if claimed.Continuation.ConnectorProvenance != value {
				t.Fatal("checkpoint dropped provenance")
			}
			finished, err := tasks.FinishTaskApproval(t.Context(), &pb.FinishTaskApprovalRequest{Id: claimed.Id, Owner: claimed.Owner, Actor: claimed.Actor, Revision: claimed.Revision, ClaimToken: claimed.ClaimedBy, Result: "later clean leg", ConnectorProvenance: turn.ProvenanceClean, Transcript: []*pb.SessionMessage{{Role: "assistant", ConnectorProvenance: turn.ProvenanceClean}}})
			if err != nil {
				t.Fatal(err)
			}
			if finished.Record.ConnectorProvenance != value {
				t.Fatal("clean final leg cleared prior provenance")
			}
			child, err := tasks.CreateTaskApproval(t.Context(), &pb.CreateTaskApprovalRequest{Owner: task.Owner, Actor: task.Actor, ParentId: task.Id})
			if err != nil {
				t.Fatal(err)
			}
			if child.Record.ConnectorProvenance != value {
				t.Fatal("child task cleared parent provenance")
			}

			item, err := inbox.Post(t.Context(), &pb.BotInboxItem{Recipient: "worker", Body: "clean brief", ConnectorProvenance: turn.ProvenanceClean})
			if err != nil {
				t.Fatal(err)
			}
			resolved, err := inbox.Resolve(t.Context(), "worker", item.Id, InboxOutcome{Result: "answer", ConnectorProvenance: value})
			if err != nil {
				t.Fatal(err)
			}
			if resolved.ConnectorProvenance != value {
				t.Fatal("inbox outcome lost provenance")
			}
		})
	}
}

func TestConnectorProvenanceRememberCannotClearOrigin(t *testing.T) {
	t.Parallel()
	for _, value := range []pb.ConnectorProvenance{turn.ProvenanceClean, turn.ProvenanceUnknown, turn.ProvenanceDerived} {
		t.Run(value.String(), func(t *testing.T) {
			log := &fakeApplier{}
			ctx := turn.WithProvenance(t.Context(), turn.ProvenanceClean)
			_, err := Remember(ctx, log, stubEmbedder{model: "stub"}, 0, &pb.EpisodicRecord{Owner: "user:alice", Context: "retained source", ConnectorProvenance: value})
			if err != nil {
				t.Fatal(err)
			}
			if len(log.entries) != 2 {
				t.Fatalf("got %d writes, want the episode and vector", len(log.entries))
			}
			if log.entries[0].GetEpisodicRecord().ConnectorProvenance != value || log.entries[1].GetVectorRecord().ConnectorProvenance != value {
				t.Fatal("clean writer cleared source provenance")
			}
		})
	}
}

func TestConnectorProvenanceStaleSessionAppend(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	activateProvenanceContract(t, svc, 7)
	for _, value := range []pb.ConnectorProvenance{turn.ProvenanceUnknown, turn.ProvenanceDerived} {
		t.Run(value.String(), func(t *testing.T) {
			id := "rest:" + value.String()
			for _, incoming := range []pb.ConnectorProvenance{value, turn.ProvenanceClean} {
				entry := &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_SessionAppend{SessionAppend: &pb.SessionAppendRecord{Session: &pb.SessionRecord{Id: id, ConnectorProvenance: incoming}}}}
				if err := svc.applyEntry(t.Context(), entry); err != nil {
					t.Fatal(err)
				}
			}
			record, err := NewSessionService(svc.raft, svc.store, SessionConfig{}).Describe(t.Context(), SessionRef{Channel: "rest", ChannelID: value.String()})
			if err != nil {
				t.Fatal(err)
			}
			if record.ConnectorProvenance != value {
				t.Fatal("stale writer cleared committed provenance")
			}
		})
	}
}

func TestConnectorProvenanceBeforeForwarding(t *testing.T) {
	t.Parallel()
	nodes := controlCluster(t)
	leader, follower := nodes[0], nodes[1]
	forwarded := 0
	follower.SetLeaderDialer(func(context.Context, string) (*grpc.ClientConn, error) {
		intercept := func(_ context.Context, _ string, request, _ any, _ *grpc.ClientConn, _ grpc.UnaryInvoker, _ ...grpc.CallOption) error {
			proposal, ok := request.(*pb.ProposeRequest)
			if !ok {
				return fmt.Errorf("unexpected forwarded request %T", request)
			}
			var entry pb.LogEntry
			if err := proto.Unmarshal(proposal.Entry, &entry); err != nil {
				return err
			}
			if entry.GetScheduledTask().ConnectorProvenance != turn.ProvenanceUnknown {
				return fmt.Errorf("connector provenance reached an older-contract leader: %v", entry.GetScheduledTask().ConnectorProvenance)
			}
			forwarded++
			result, err := leader.Apply(proposal.Entry, time.Second)
			if err != nil {
				return err
			}
			if applied, ok := result.(error); ok {
				return applied
			}
			return nil
		}
		return grpc.NewClient("passthrough:///provenance-test", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithUnaryInterceptor(intercept))
	})
	for _, value := range []pb.ConnectorProvenance{turn.ProvenanceClean, turn.ProvenanceDerived} {
		entry := &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "forwarded-provenance", Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: &pb.ScheduledTaskRecord{Id: "forwarded-provenance", ConnectorProvenance: value}}}
		raw, err := proto.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := follower.ApplyOrForward(t.Context(), raw, time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if forwarded != 2 {
		t.Fatal("writes did not traverse the forwarding boundary")
	}
}
