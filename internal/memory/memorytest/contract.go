// Package memorytest provides explicit persisted-contract fixtures for service tests.
package memorytest

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/raft"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/memory"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// ActivateTeams constructs an already-activated fixture before a test attaches
// its synthetic log. Production upgrades must use operator control and Raft.
func ActivateTeams(t testing.TB, store *memory.Store) {
	t.Helper()
	state, err := store.ContractState()
	if err != nil {
		t.Fatal(err)
	}
	if state.Active >= 2 {
		return
	}
	fsm := memory.NewFSM(store)
	for i, action := range []string{"prepare", "finalize"} {
		raw, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_Upgrade{Upgrade: &pb.UpgradeCommand{Action: action, TransitionId: "fixture", Target: 2, MembershipIndex: 1, MemberIds: []string{"fixture"}}}})
		if err != nil {
			t.Fatal(err)
		}
		if result := fsm.Apply(&raft.Log{Index: uint64(i + 1), Data: raw}); result != nil {
			t.Fatal(result)
		}
	}
	if err := store.Delete(memory.BucketRaftMeta, memory.KeyLastAppliedIndex); err != nil {
		t.Fatal(err)
	}
}

// ActivateContracts walks a running cluster through each contract up to target, as an operator would.
func ActivateContracts(t testing.TB, node *memory.RaftNode, target uint32) {
	t.Helper()
	for {
		state, err := node.FSM().Store().ContractState()
		if err != nil {
			t.Fatal(err)
		}
		if state.Active >= target {
			return
		}
		next := state.Active + 1
		for _, action := range []string{"prepare", "finalize"} {
			req := &pb.ChangeUpgradeRequest{Action: action, TransitionId: fmt.Sprintf("fixture-%d", next), Target: next, ExpectedEpoch: state.Epoch}
			if _, err := node.ChangeUpgrade(context.Background(), req); err != nil {
				t.Fatalf("activate contract %d: %v", next, err)
			}
		}
	}
}

// ActivateEmbeddingOutbox constructs a contract-3 fixture before attaching a synthetic log.
func ActivateEmbeddingOutbox(t testing.TB, store *memory.Store) {
	t.Helper()
	ActivateTeams(t, store)
	state, err := store.ContractState()
	if err != nil {
		t.Fatal(err)
	}
	if state.Active >= 3 {
		return
	}
	fsm := memory.NewFSM(store)
	for i, action := range []string{"prepare", "finalize"} {
		raw, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_Upgrade{Upgrade: &pb.UpgradeCommand{Action: action, TransitionId: "outbox-fixture", Target: 3, ExpectedEpoch: state.Epoch, MembershipIndex: 1, MemberIds: []string{"fixture"}}}})
		if err != nil {
			t.Fatal(err)
		}
		if result := fsm.Apply(&raft.Log{Index: uint64(i + 1), Data: raw}); result != nil {
			t.Fatal(result)
		}
	}
	if err := store.Delete(memory.BucketRaftMeta, memory.KeyLastAppliedIndex); err != nil {
		t.Fatal(err)
	}
}

// ActivateWorkAudience constructs the current audience-aware writer fixture without network transport.
func ActivateWorkAudience(t testing.TB, store *memory.Store) {
	t.Helper()
	activateWorkContract(t, store, 6)
}

// ActivateConnectorProvenance constructs a contract-7 fixture before a synthetic log is attached.
func ActivateConnectorProvenance(t testing.TB, store *memory.Store) {
	t.Helper()
	activateWorkContract(t, store, 7)
}

func activateWorkContract(t testing.TB, store *memory.Store, target uint32) {
	t.Helper()
	state, err := store.ContractState()
	if err != nil {
		t.Fatal(err)
	}
	// On a restart the contract is already active; clearing the applied index then would replay Raft.
	if state.Active >= target {
		return
	}
	fsm := memory.NewFSM(store)
	index := uint64(1)
	for next := state.Active + 1; next <= target; next++ {
		for _, action := range []string{"prepare", "finalize"} {
			raw, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_Upgrade{Upgrade: &pb.UpgradeCommand{Action: action, TransitionId: fmt.Sprintf("audience-fixture-%d", next), Target: next, ExpectedEpoch: state.Epoch, MembershipIndex: 1, MemberIds: []string{"fixture"}}}})
			if err != nil {
				t.Fatal(err)
			}
			if result := fsm.Apply(&raft.Log{Index: index, Data: raw}); result != nil {
				t.Fatal(result)
			}
			index++
		}
		state.Epoch++
	}
	if err := store.Delete(memory.BucketRaftMeta, memory.KeyLastAppliedIndex); err != nil {
		t.Fatal(err)
	}
}

// ActivateUntrustedExposure constructs a contract-8 fixture without a live cluster.
func ActivateUntrustedExposure(t testing.TB, store *memory.Store) {
	t.Helper()
	activateWorkContract(t, store, 8)
}

// ActivateLocalOnly constructs a contract-17 fixture before a synthetic log is attached.
func ActivateLocalOnly(t testing.TB, store *memory.Store) {
	t.Helper()
	activateWorkContract(t, store, 17)
}

// ActivateSessionFloor constructs a fixture whose contract admits persisted session and continuation floors.
func ActivateSessionFloor(t testing.TB, store *memory.Store) {
	t.Helper()
	activateWorkContract(t, store, memory.ContractSessionFloor)
}
