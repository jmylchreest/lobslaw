package memory

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/dataformat"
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
			if _, err := svc.raft.Apply(raw, time.Second); err == nil || !strings.Contains(err.Error(), "contract 6") {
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
