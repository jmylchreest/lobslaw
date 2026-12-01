package plan

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/internal/watch"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestAddWatchRequiresContractOwnerAndDelivery(t *testing.T) {
	svc, node, store := newHarness(t)
	c := &pb.AgentCommitment{Id: "watch", DueAt: timestamppb.New(time.Now()), Owner: "user:alice", CreatedFor: "alice", HandlerRef: watch.HandlerRef, Params: map[string]string{watch.ParamChannel: "rest", watch.ParamChatID: "console"}, Watch: &pb.WatchState{Digest: "forged"}}
	add := func(want string) {
		t.Helper()
		_, err := svc.AddCommitment(t.Context(), &pb.AddCommitmentRequest{Commitment: c})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("AddCommitment = %v, want %q", err, want)
		}
		if _, err := store.Get(memory.BucketCommitments, c.Id); !memory.IsNotFound(err) {
			t.Fatalf("refused watch was written: %v", err)
		}
	}
	add("contract 4")
	memorytest.ActivateContracts(t, node, 4)
	add("could never tell you")
	var asked []string
	routeErr := errors.New("no bound channel")
	svc.SetWatchReachable(func(_ context.Context, user, channel, chatID string) error {
		asked = []string{user, channel, chatID}
		return routeErr
	})
	add("no bound channel")
	if !slices.Equal(asked, []string{"alice", "rest", "console"}) {
		t.Fatalf("checked the wrong route: %v", asked)
	}
	c.Owner = ""
	add("identified owner")
	c.Owner = "user:alice"
	routeErr = nil
	if _, err := svc.AddCommitment(t.Context(), &pb.AddCommitmentRequest{Commitment: c}); err != nil {
		t.Fatal(err)
	}
	raw, err := store.Get(memory.BucketCommitments, c.Id)
	if err != nil {
		t.Fatal(err)
	}
	var stored pb.AgentCommitment
	if err := proto.Unmarshal(raw, &stored); err != nil || stored.Watch != nil {
		t.Fatalf("caller seeded watch state: %+v %v", &stored, err)
	}
}
