package memory

import (
	"errors"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/ids"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestReviewInboxAdmissionSurvivesPruneAndRetriesRejectedWrites(t *testing.T) {
	svc, _ := newReviewStack(t, contractReviewState)
	inbox := NewInboxService(svc.raft, svc.store, 1)
	ctx := t.Context()
	draft := &pb.BotInboxItem{Recipient: "reviewer", RequestedBy: "user:alice", Sender: "operator", Body: "pinned review", CorrelationId: ReviewInboxPlanPrefix + "plan"}
	id, at := ids.New(), time.Now()
	blocker := post(t, inbox, draft.Recipient, "occupy queue", 0)
	if _, err := inbox.PostOnce(ctx, draft, id, at); !errors.Is(err, ErrInboxFull) {
		t.Fatalf("expected full inbox: %v", err)
	}
	if admitted, err := inbox.ReviewInboxAdmitted(draft.Recipient, id); err != nil || admitted {
		t.Fatalf("rejected write left an admission: %t, %v", admitted, err)
	}
	if _, err := inbox.Cancel(ctx, draft.Recipient, blocker.Id); err != nil {
		t.Fatal(err)
	}
	accepted, err := inbox.PostOnce(ctx, draft, id, at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inbox.Cancel(ctx, draft.Recipient, id); err != nil {
		t.Fatal(err)
	}
	if _, err := inbox.PruneTerminal(ctx, -time.Hour); err != nil {
		t.Fatal(err)
	}
	// Recreate the service to exercise the persisted admission, independent of the inbox row.
	inbox = NewInboxService(svc.raft, svc.store, 1)
	if _, err := inbox.Get(ctx, draft.Recipient, id); !errors.Is(err, ErrInboxNotFound) {
		t.Fatalf("terminal inbox row was not pruned: %v", err)
	}
	if _, err := inbox.PostOnce(ctx, draft, id, at); !errors.Is(err, ErrReviewInboxRetired) {
		t.Fatalf("expired work was readmitted: %v", err)
	}
	// A stale producer can race past the service lookup. The FSM must still refuse the claim.
	if err := inbox.apply(ctx, pb.LogOp_LOG_OP_CLAIM, accepted, new(uint64), ""); !errors.Is(err, ErrReviewInboxRetired) {
		t.Fatalf("Raft accepted a stale admission: %v", err)
	}
}
