package memory

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/dataformat"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func watchCommitmentEntry(op pb.LogOp) *pb.LogEntry {
	entry := &pb.LogEntry{Op: op, Id: "w1", Payload: &pb.LogEntry_Commitment{Commitment: &pb.AgentCommitment{
		Id: "w1", Status: "pending", HandlerRef: "agent:watch",
		Watch: &pb.WatchState{Digest: "d", Observation: "£212.00"},
	}}}
	if op == pb.LogOp_LOG_OP_CLAIM {
		entry.ExpectedRevision = new(uint64(0))
	}
	return entry
}

func TestWatchStateProposalAndApplyGates(t *testing.T) {
	svc := newTestServiceStack(t)
	for _, active := range []uint32{1, 2, 3} {
		for _, op := range []pb.LogOp{pb.LogOp_LOG_OP_PUT, pb.LogOp_LOG_OP_CLAIM} {
			raw, err := proto.Marshal(watchCommitmentEntry(op))
			if err != nil {
				t.Fatal(err)
			}
			if state, _ := svc.store.ContractState(); state.Active < active {
				activateOutboxServiceContract(t, svc, active)
			}
			before := svc.raft.fsm.lastApplied()
			if _, err := svc.raft.Apply(raw, time.Second); err == nil || !strings.Contains(err.Error(), "contract 4") {
				t.Fatalf("contract %d accepted a %v carrying watch state: %v", active, op, err)
			}
			if svc.raft.fsm.lastApplied() != before || svc.raft.fsm.Failure() != nil {
				t.Fatal("refused proposal reached FSM")
			}
			// A forwarded or raw command skips the proposer; the replica must refuse it too.
			// The same halt as any committed entry this replica cannot interpret: no advance, so it applies after upgrade.
			fsm := NewFSM(newContractOutboxStore(t, active))
			if result := fsm.Apply(&raft.Log{Index: 7, Data: raw}); result == nil || !errors.Is(fsm.Failure(), ErrFSMUnsupported) || !strings.Contains(fsm.Failure().Error(), "contract 4") {
				t.Fatalf("replica on contract %d applied watch state: %v", active, result)
			}
			if fsm.lastApplied() != 0 {
				t.Fatalf("the refused entry advanced the applied index to %d", fsm.lastApplied())
			}
		}
	}
	plain, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: "plain", Payload: &pb.LogEntry_Commitment{Commitment: &pb.AgentCommitment{Id: "plain", Status: "pending"}}})
	if err != nil {
		t.Fatal(err)
	}
	if result, err := svc.raft.Apply(plain, time.Second); err != nil || result != nil {
		t.Fatalf("contract 3 refused a commitment without watch state: %v %v", result, err)
	}

	activateOutboxServiceContract(t, svc, 4)
	raw, err := proto.Marshal(watchCommitmentEntry(pb.LogOp_LOG_OP_PUT))
	if err != nil {
		t.Fatal(err)
	}
	if result, err := svc.raft.Apply(raw, time.Second); err != nil || result != nil {
		t.Fatalf("contract 4 refused watch state: %v %v", result, err)
	}
	if !svc.store.WatchStateActive() {
		t.Fatal("contract 4 active but watch state reported dormant")
	}
}

func TestWatchStateGateSharesTheContract2Walker(t *testing.T) {
	t.Parallel()
	commitment, err := proto.Marshal(watchCommitmentEntry(pb.LogOp_LOG_OP_PUT).GetCommitment())
	if err != nil {
		t.Fatal(err)
	}
	execution := &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_TaskApproval{TaskApproval: &pb.TaskApprovalRecord{Id: "task", Continuation: &pb.Continuation{BotId: "worker"}}}}
	imported := &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_ArchiveBatch{ArchiveBatch: &pb.ArchiveBatch{Records: []*pb.ArchiveMutation{{Kind: "commitments", Id: "w1", Payload: commitment}}}}}
	for _, test := range []struct {
		name  string
		entry *pb.LogEntry
		needs uint32
	}{
		{"execution metadata", execution, contractTeams},
		{"watch state", watchCommitmentEntry(pb.LogOp_LOG_OP_PUT), contractWatchState},
		{"imported watch state", imported, contractWatchState},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			for active := uint32(1); active <= contractWatchState; active++ {
				err := validateContractEntry(test.entry, dataformat.ContractState{Active: active})
				if refused := err != nil; refused != (active < test.needs) {
					t.Errorf("contract %d: %v; needs contract %d", active, err, test.needs)
				}
				if err != nil && !strings.Contains(err.Error(), fmt.Sprintf("contract %d", test.needs)) {
					t.Errorf("contract %d refusal names the wrong contract: %v", active, err)
				}
			}
		})
	}
}

func bucketNames(t *testing.T, s *Store) []string {
	t.Helper()
	var names []string
	if err := s.loadDB().View(func(tx *bolt.Tx) error {
		return tx.ForEach(func(name []byte, _ *bolt.Bucket) error { names = append(names, string(name)); return nil })
	}); err != nil {
		t.Fatal(err)
	}
	return names
}

func storeFormat(t *testing.T, s *Store) StateFormat {
	t.Helper()
	var format StateFormat
	if err := s.loadDB().View(func(tx *bolt.Tx) error { var err error; format, err = readStateFormat(tx); return err }); err != nil {
		t.Fatal(err)
	}
	return format
}

// A contract-3 cluster on this binary must keep writing what a contract-3 binary reads, until 4 is activated.
func TestWatchContractDormantSnapshotStaysContract3(t *testing.T) {
	t.Parallel()
	s := newContractOutboxStore(t, 3)
	if got := storeFormat(t, s); got.Version != 3 || got.Protocol != dataformat.EmbedOutboxStateProtocol {
		t.Fatalf("contract-3 store records %+v", got)
	}
	snapshot := snapshotOutboxTest(t, s)
	restored, err := OpenStore(filepath.Join(t.TempDir(), "state.db"), s.key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restored.Close() }()
	if err := NewFSM(restored).Restore(io.NopCloser(bytes.NewReader(snapshot))); err != nil {
		t.Fatal(err)
	}
	if state, err := restored.ContractState(); err != nil || state.Active != 3 || restored.WatchStateActive() {
		t.Fatalf("restored contract-3 snapshot as %+v %v", state, err)
	}
	if got := storeFormat(t, restored); got.Version != 3 || got.Protocol != dataformat.EmbedOutboxStateProtocol {
		t.Fatalf("restored snapshot records %+v", got)
	}

	before := bucketNames(t, s)
	if err := s.loadDB().Update(func(tx *bolt.Tx) error { return activateContract(tx, 4, s.cipher) }); err != nil {
		t.Fatal(err)
	}
	if after := bucketNames(t, s); !slices.Equal(before, after) {
		t.Errorf("activating contract 4 changed buckets %v → %v; watch state lives on the commitment", before, after)
	}
	if got := storeFormat(t, s); got.Version != 4 || got.Protocol != dataformat.WatchStateProtocol {
		t.Fatalf("activated store records %+v", got)
	}
}

func TestWatchContractMigrationPreservesActiveContract(t *testing.T) {
	t.Parallel()
	for _, active := range []uint32{3, 4} {
		t.Run(fmt.Sprint(active), func(t *testing.T) {
			t.Parallel()
			s := newContractOutboxStore(t, active)
			if err := upgradeStateDB(s.loadDB(), s.cipher); err != nil {
				t.Fatal(err)
			}
			if state, err := s.ContractState(); err != nil || state.Active != active {
				t.Fatalf("migration moved contract %d to %+v %v", active, state, err)
			}
			if got := storeFormat(t, s); got.Version != int(active) || got.Protocol != dataformat.StateProtocol(int(active)) {
				t.Fatalf("migration recorded %+v", got)
			}
		})
	}
}
