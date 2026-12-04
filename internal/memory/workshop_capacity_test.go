package memory

import (
	"errors"
	"fmt"
	"testing"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestWorkshopCapacityRejectsEleventhRefundsDeletedSlot(t *testing.T) {
	stack := newTestServiceStack(t)
	for target := contractTeams; target <= contractBotCapacity; target++ {
		state, err := stack.store.ContractState()
		if err != nil {
			t.Fatal(err)
		}
		if state.Active < target {
			activateOutboxServiceContract(t, stack, target)
		}
	}
	svc := NewBotService(stack.raft, stack.store)
	ctx := t.Context()
	create := func(id, group string) error {
		_, err := svc.Put(ctx, &pb.BotRecord{Id: id, Owner: "user:alice", GroupId: group, Enabled: true}, 0)
		return err
	}
	for i := range 10 {
		if err := create(fmt.Sprintf("worker-%d", i), "workshop"); err != nil {
			t.Fatal(err)
		}
	}
	if err := create("another", "workshop"); !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("admitted an eleventh hob: %v", err)
	}
	if err := create("elsewhere", "second"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, "worker-0"); err != nil {
		t.Fatal(err)
	}
	if err := create("replacement", "workshop"); err != nil {
		t.Fatalf("retired hob consumed a slot: %v", err)
	}
}
