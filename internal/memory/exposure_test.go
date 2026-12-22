package memory

import (
	"fmt"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/dataformat"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestExposureContractWrites(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	activateProvenanceContract(t, svc, 7)
	for _, active := range []uint32{7, 8} {
		if active == 8 {
			activateProvenanceContract(t, svc, 8)
		}
		entries := []*pb.LogEntry{
			{Op: pb.LogOp_LOG_OP_PUT, Id: "routine", Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: &pb.ScheduledTaskRecord{Id: "routine", UntrustedExposure: true, ConnectorProvenance: turn.ProvenanceDerived}}},
			{Op: pb.LogOp_LOG_OP_PUT, Id: "prompt", Payload: &pb.LogEntry_Prompt{Prompt: &pb.PromptRecord{Id: "prompt", Continuation: &pb.Continuation{UntrustedExposure: true, Messages: []*pb.SessionMessage{{UntrustedExposure: true}}}}}},
			{Op: pb.LogOp_LOG_OP_PUT, Id: "task", Payload: &pb.LogEntry_TaskApproval{TaskApproval: &pb.TaskApprovalRecord{Id: "task", UntrustedExposure: true, Transcript: []*pb.SessionMessage{{UntrustedExposure: true}}}}},
			{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_SessionAppend{SessionAppend: &pb.SessionAppendRecord{Session: &pb.SessionRecord{Id: "rest:chat", UntrustedExposure: true}, Messages: []*pb.SessionMessage{{SessionId: "rest:chat", Seq: uint64(active), UntrustedExposure: true}}}}},
		}
		for _, entry := range entries {
			if err := validateContractEntry(entry, dataformat.ContractState{Active: active}); (err == nil) != (active == 8) {
				t.Fatalf("strict contract-%d gate: %v", active, err)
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
			if above := fieldAbove(got.ProtoReflect(), active); above != 0 {
				t.Fatalf("unsupported field remains: %d", above)
			}
			if (proto.Equal(entry, &got)) != (active == 8) {
				t.Fatalf("wrong clearing at contract %d", active)
			}
			if err := svc.applyEntry(t.Context(), entry); err != nil {
				t.Fatalf("ordinary write at contract %d: %v", active, err)
			}
		}
		raw, err := svc.store.Get(BucketScheduledTasks, "routine")
		if err != nil {
			t.Fatal(err)
		}
		var record pb.ScheduledTaskRecord
		if err := proto.Unmarshal(raw, &record); err != nil {
			t.Fatal(err)
		}
		if record.UntrustedExposure != (active == 8) || record.ConnectorProvenance != turn.ProvenanceDerived {
			t.Fatalf("wrong persisted state: %v", &record)
		}
	}
}

func TestExposureAllSchemaFieldsRequireEight(t *testing.T) {
	t.Parallel()
	messages := pb.File_lobslaw_v1_lobslaw_proto.Messages()
	found := 0
	for i := 0; i < messages.Len(); i++ {
		message := messages.Get(i)
		field := message.Fields().ByName("untrusted_exposure")
		if field == nil {
			continue
		}
		found++
		if fieldContract(field) != 8 || message.Fields().ByName("connector_provenance") == nil {
			t.Fatalf("ungated exposure: %s", field.FullName())
		}
	}
	if found != 13 {
		t.Fatalf("checked %d fields, want 13", found)
	}
	if step, _ := (dataformat.ContractState{Active: 7}).AutomaticStep(); step.Target != 0 {
		t.Fatal("contract 8 became automatic")
	}
}

func TestExposureSessionSummaryAndConditionalWrite(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	activateProvenanceContract(t, svc, 8)
	sessions := NewSessionService(svc.raft, svc.store, SessionConfig{MaxMessages: 1})
	ref := SessionRef{Channel: "rest", ChannelID: "exposure"}
	for i, exposed := range []bool{true, false} {
		if _, err := sessions.Append(t.Context(), ref, fmt.Sprint(i), []TranscriptMessage{{Role: "assistant", Content: "retained result", ConnectorProvenance: turn.ProvenanceDerived, UntrustedExposure: exposed}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := putTestSummary(t, sessions, ref, "summary", 2, turn.ProvenanceClean, false); err != nil {
		t.Fatal(err)
	}
	transcript, err := sessions.LoadTranscript(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if !transcript.UntrustedExposure || transcript.ConnectorProvenance != turn.ProvenanceDerived {
		t.Fatal("trim or summary cleared trust markers")
	}
	current := transcript.Record
	replacement := proto.CloneOf(current)
	replacement.ConnectorProvenance, replacement.UntrustedExposure = turn.ProvenanceClean, false
	if err := sessions.writeSession(t.Context(), &pb.SessionAppendRecord{Session: replacement, ExpectedSession: current}, false); err != nil {
		t.Fatal(err)
	}
	transcript, err = sessions.LoadTranscript(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if !transcript.UntrustedExposure || transcript.ConnectorProvenance != turn.ProvenanceDerived {
		t.Fatal("conditional session write cleared committed trust markers")
	}
}

func TestExposureDerivedMemories(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	activateProvenanceContract(t, svc, 8)
	store := svc.store
	dream := NewDreamRunner(svc.raft, store, &stubSummarizer{summary: "summary", embedding: []float32{1, 0}}, DreamConfig{}, nil)
	now := fixedNow()
	source := &pb.EpisodicRecord{Id: "source", Owner: "user:alice", Event: "untrusted source", UntrustedExposure: true}
	if err := dream.consolidate(t.Context(), []scoredRecord{{id: source.Id, record: source}}, now); err != nil {
		t.Fatal(err)
	}
	exposed := false
	if err := store.ForEach(BucketVectorRecords, func(_ string, raw []byte) error {
		var record pb.VectorRecord
		if err := proto.Unmarshal(raw, &record); err != nil {
			return err
		}
		exposed = exposed || record.UntrustedExposure
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !exposed {
		t.Fatal("consolidation lost exposure")
	}
	seedCommitment(t, store, &pb.AgentCommitment{Id: "delivered", Owner: "user:alice", Status: "done", DueAt: timestamppb.New(now.Add(-48 * time.Hour)), Reason: "untrusted reminder", UntrustedExposure: true})
	if _, _, err := dream.digestCommitments(now); err != nil {
		t.Fatal(err)
	}
	exposed = false
	if err := store.ForEach(BucketEpisodicRecords, func(_ string, raw []byte) error {
		var record pb.EpisodicRecord
		if err := proto.Unmarshal(raw, &record); err != nil {
			return err
		}
		exposed = exposed || record.UntrustedExposure
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !exposed {
		t.Fatal("digest lost exposure")
	}
	seedEpisodic(t, store, source)
	dream.embedder = stubEmbedder{model: "stub"}
	id, err := dream.mergeCluster(t.Context(), &pb.Cluster{Records: []*pb.VectorRecord{{Owner: "user:alice", SourceIds: []string{source.Id}, UntrustedExposure: true}}}, &Adjudication{Consolidated: "merged"}, now)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := store.Get(BucketEpisodicRecords, id)
	if err != nil {
		t.Fatal(err)
	}
	var merged pb.EpisodicRecord
	if err := proto.Unmarshal(raw, &merged); err != nil {
		t.Fatal(err)
	}
	if !merged.UntrustedExposure {
		t.Fatal("merge lost exposure")
	}
}
