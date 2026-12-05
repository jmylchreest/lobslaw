package memory

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/dataformat"
	"github.com/jmylchreest/lobslaw/internal/ids"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func audienceEntries(t *testing.T) map[string]*pb.LogEntry {
	t.Helper()
	entries := map[string]*pb.LogEntry{
		"routine":              {Op: pb.LogOp_LOG_OP_PUT, Id: "routine", Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: &pb.ScheduledTaskRecord{Id: "routine", SharedConversation: new(true)}}},
		"inbox":                {Op: pb.LogOp_LOG_OP_PUT, Id: "item", Payload: &pb.LogEntry_BotInbox{BotInbox: &pb.BotInboxItem{Id: "item", Recipient: "worker", Body: "read", SharedConversation: new(true)}}},
		"continuation":         {Op: pb.LogOp_LOG_OP_PUT, Id: "prompt", Payload: &pb.LogEntry_Prompt{Prompt: &pb.PromptRecord{Id: "prompt", Continuation: &pb.Continuation{SharedConversation: new(true)}}}},
		"private continuation": {Op: pb.LogOp_LOG_OP_PUT, Id: "task", Payload: &pb.LogEntry_TaskApproval{TaskApproval: &pb.TaskApprovalRecord{Id: "task", Continuation: &pb.Continuation{SharedConversation: new(false)}}}},
	}
	for name, entry := range entries {
		var record proto.Message
		kind := ""
		switch payload := entry.Payload.(type) {
		case *pb.LogEntry_ScheduledTask:
			record, kind = payload.ScheduledTask, "scheduled-tasks"
		case *pb.LogEntry_BotInbox:
			record, kind = payload.BotInbox, "inbox"
		default:
			continue
		}
		raw, err := proto.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		entries["imported "+name] = &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_ArchiveBatch{ArchiveBatch: &pb.ArchiveBatch{Records: []*pb.ArchiveMutation{{Kind: kind, Id: entry.Id, Payload: raw}}}}}
	}
	return entries
}

func TestWorkAudienceWritesFollowActiveContract(t *testing.T) {
	t.Parallel()
	svc := newTestServiceStack(t)
	for target := uint32(2); target <= 5; target++ {
		activateOutboxServiceContract(t, svc, target)
	}
	inbox := NewInboxService(svc.raft, svc.store, 0)
	prompts, err := NewPromptStore(PromptStoreConfig{Raft: svc.raft, Store: svc.store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewBotService(svc.raft, svc.store).Put(t.Context(), &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	tasks, err := NewTaskApprovalStore(svc.raft, svc.store)
	if err != nil {
		t.Fatal(err)
	}
	for _, active := range []uint32{5, 6} {
		if active == 6 {
			activateOutboxServiceContract(t, svc, active)
		}
		for _, audience := range []*bool{nil, new(false), new(true)} {
			name := "missing"
			if audience != nil {
				name = fmt.Sprint(*audience)
			}
			t.Run(fmt.Sprintf("contract-%d/%s", active, name), func(t *testing.T) {
				t.Run("inbox", func(t *testing.T) {
					posted, err := inbox.Post(t.Context(), &pb.BotInboxItem{Recipient: "worker", Body: "read", SharedConversation: audience})
					if err != nil {
						t.Fatal(err)
					}
					got, err := inbox.Get(t.Context(), posted.Recipient, posted.Id)
					if err != nil {
						t.Fatal(err)
					}
					checkWorkAudience(t, active, got.SharedConversation, audience)
				})
				t.Run("routine", func(t *testing.T) {
					entry := &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: t.Name(), Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: &pb.ScheduledTaskRecord{Id: t.Name(), SharedConversation: audience}}}
					if err := svc.applyEntry(t.Context(), entry); err != nil {
						t.Fatal(err)
					}
					raw, err := svc.store.Get(BucketScheduledTasks, entry.Id)
					if err != nil {
						t.Fatal(err)
					}
					var got pb.ScheduledTaskRecord
					if err := proto.Unmarshal(raw, &got); err != nil {
						t.Fatal(err)
					}
					checkWorkAudience(t, active, got.SharedConversation, audience)
				})
				t.Run("prompt continuation", func(t *testing.T) {
					created, err := prompts.Create(&pb.PromptRecord{Continuation: &pb.Continuation{SharedConversation: audience, BotId: "worker"}})
					if err != nil {
						t.Fatal(err)
					}
					got, err := prompts.Get(created.Id)
					if err != nil {
						t.Fatal(err)
					}
					if got.Continuation == nil || got.Continuation.BotId != "worker" {
						t.Fatal("continuation execution metadata lost")
					}
					checkWorkAudience(t, active, got.Continuation.SharedConversation, audience)
				})
				t.Run("task continuation", func(t *testing.T) {
					task := createTask(t, tasks, "")
					next := cloneTask(task)
					next.Continuation = &pb.Continuation{SharedConversation: audience, BotId: "worker"}
					if err := tasks.write(t.Context(), task, next); err != nil {
						t.Fatal(err)
					}
					got, err := tasks.load(task.Id, task.Owner)
					if err != nil {
						t.Fatal(err)
					}
					if got.Continuation == nil || got.Continuation.BotId != "worker" {
						t.Fatal("continuation execution metadata lost")
					}
					checkWorkAudience(t, active, got.Continuation.SharedConversation, audience)
				})
				t.Run("task admission", func(t *testing.T) {
					id := ids.New()
					task := &pb.TaskApprovalRecord{Id: id, Owner: "user:alice", Actor: "bot:worker", Continuation: &pb.Continuation{SharedConversation: audience, BotId: "worker"}}
					item := &pb.BotInboxItem{Id: id, Recipient: "worker", RequestedBy: task.Owner, TaskId: id, Body: "read", SharedConversation: audience}
					entry := &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_TaskAdmission{TaskAdmission: &pb.TaskAdmission{Task: task, Inbox: item, MaxPending: DefaultInboxMaxPending}}}
					if err := svc.applyEntry(t.Context(), entry); err != nil {
						t.Fatal(err)
					}
					gotItem, err := inbox.Get(t.Context(), item.Recipient, id)
					if err != nil {
						t.Fatal(err)
					}
					checkWorkAudience(t, active, gotItem.SharedConversation, audience)
					gotTask, err := tasks.load(id, task.Owner)
					if err != nil {
						t.Fatal(err)
					}
					if gotTask.Continuation == nil || gotTask.Continuation.BotId != "worker" {
						t.Fatal("admission continuation execution metadata lost")
					}
					checkWorkAudience(t, active, gotTask.Continuation.SharedConversation, audience)
				})
			})
		}
	}
}

func checkWorkAudience(t *testing.T, active uint32, got, want *bool) {
	t.Helper()
	if active < contractWorkAudience {
		want = nil
	}
	if (got == nil) != (want == nil) || got != nil && *got != *want {
		t.Fatalf("audience = %v, want %v", got, want)
	}
	if active < contractWorkAudience && !turn.RestoreSharedConversation(got, false) {
		t.Fatal("omitted audience restored as private")
	}
}

func TestWorkAudienceOmittedBeforeForwarding(t *testing.T) {
	t.Parallel()
	nodes := controlCluster(t)
	leader, follower := nodes[0], nodes[1]
	forwarded := false
	follower.SetLeaderDialer(func(context.Context, string) (*grpc.ClientConn, error) {
		intercept := func(_ context.Context, _ string, req, _ any, _ *grpc.ClientConn, _ grpc.UnaryInvoker, _ ...grpc.CallOption) error {
			proposal, ok := req.(*pb.ProposeRequest)
			if !ok {
				return fmt.Errorf("unexpected forwarded request %T", req)
			}
			var entry pb.LogEntry
			if err := proto.Unmarshal(proposal.Entry, &entry); err != nil {
				return err
			}
			if entry.GetScheduledTask().SharedConversation != nil {
				return errors.New("audience reached a leader before activation")
			}
			forwarded = true
			result, err := leader.Apply(proposal.Entry, time.Second)
			if err != nil {
				return err
			}
			if applied, ok := result.(error); ok {
				return applied
			}
			return nil
		}
		return grpc.NewClient("passthrough:///audience-test", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithUnaryInterceptor(intercept))
	})
	entry := &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "forwarded-audience", Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: &pb.ScheduledTaskRecord{Id: "forwarded-audience", SharedConversation: new(true)}}}
	raw, err := proto.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := follower.ApplyOrForward(t.Context(), raw, time.Second); err != nil {
		t.Fatal(err)
	}
	if !forwarded {
		t.Fatal("write did not traverse the forwarding boundary")
	}
}

func TestWorkAudienceProposalAndApplyGates(t *testing.T) {
	svc := newTestServiceStack(t)
	for target := uint32(2); target <= 5; target++ {
		activateOutboxServiceContract(t, svc, target)
	}
	for name, entry := range audienceEntries(t) {
		t.Run(name, func(t *testing.T) {
			for active := uint32(1); active <= 6; active++ {
				err := validateContractEntry(entry, dataformat.ContractState{Active: active})
				if (err != nil) != (active < 6) {
					t.Fatalf("contract %d: %v", active, err)
				}
			}
			raw, err := proto.Marshal(entry)
			if err != nil {
				t.Fatal(err)
			}
			before := svc.raft.fsm.lastApplied()
			if err := svc.raft.validateProposal(raw); err == nil || !strings.Contains(err.Error(), "contract 6") {
				t.Fatalf("proposal accepted: %v", err)
			}
			if svc.raft.fsm.lastApplied() != before || svc.raft.fsm.Failure() != nil {
				t.Fatal("refused proposal reached FSM")
			}
			fsm := NewFSM(newContractOutboxStore(t, 5))
			if result := fsm.Apply(&raft.Log{Index: 7, Data: raw}); result == nil || !errors.Is(fsm.Failure(), ErrFSMUnsupported) {
				t.Fatalf("replica applied unsupported audience: %v", result)
			}
		})
	}
	activateOutboxServiceContract(t, svc, 6)
	entry := audienceEntries(t)["routine"]
	raw, err := proto.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	if result, err := svc.raft.Apply(raw, time.Second); err != nil || result != nil {
		t.Fatalf("activated audience refused: %v %v", result, err)
	}
}

func TestWorkAudienceMigrationAndSnapshotPreserveContract(t *testing.T) {
	for _, active := range []uint32{5, 6} {
		t.Run(fmt.Sprint(active), func(t *testing.T) {
			s := newContractOutboxStore(t, active)
			if err := upgradeStateDB(s.loadDB(), s.cipher); err != nil {
				t.Fatal(err)
			}
			if got := storeFormat(t, s); got.Version != int(active) || got.Protocol != dataformat.StateProtocol(int(active)) {
				t.Fatalf("migration changed contract: %+v", got)
			}
			snapshot := snapshotOutboxTest(t, s)
			restored, err := OpenStore(filepath.Join(t.TempDir(), "state.db"), s.key)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := restored.Close(); err != nil {
					t.Error(err)
				}
			})
			if err := NewFSM(restored).Restore(io.NopCloser(bytes.NewReader(snapshot))); err != nil {
				t.Fatal(err)
			}
			if got := storeFormat(t, restored); got.Version != int(active) || got.Protocol != dataformat.StateProtocol(int(active)) {
				t.Fatalf("snapshot changed contract: %+v", got)
			}
		})
	}
}
