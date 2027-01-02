package memory

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestShadowReviewLeaseExpiryRestartsBeforeApprovalReads(t *testing.T) {
	for _, list := range []bool{false, true} {
		name := "get"
		if list {
			name = "list"
		}
		t.Run(name, func(t *testing.T) {
			for _, test := range []shadowExpiryCase{
				{name: "no checkpoint", contract: contractTaskRestart},
				{name: "recoverable checkpoint", contract: contractTaskRestart, checkpoint: true},
				{name: "expired checkpoint", contract: contractTaskRestart, checkpoint: true, expiredCheckpoint: true},
				{name: "restart contract inactive", contract: contractReviewHistory},
				{name: "caller authority expired", contract: contractTaskRestart, expired: true},
			} {
				t.Run(test.name, func(t *testing.T) { checkShadowExpiry(t, list, test) })
			}
		})
	}
}

type shadowExpiryCase struct {
	name              string
	contract          uint32
	checkpoint        bool
	expired           bool
	expiredCheckpoint bool
}

func checkShadowExpiry(t *testing.T, list bool, test shadowExpiryCase) {
	t.Helper()
	raft, fsm := newTestRaft(t)
	activateDirect(t, fsm.store, test.contract)
	if _, err := NewBotService(raft, fsm.store).Put(t.Context(), &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	tasks, err := NewTaskApprovalStore(raft, fsm.store)
	if err != nil {
		t.Fatal(err)
	}
	inbox := NewInboxService(raft, fsm.store, 0)
	claims := &pb.Claims{UserId: "alice"}
	if test.expired {
		claims.ExpiresAt = timestamppb.New(time.Now().Add(time.Minute))
	}
	_, err = inbox.PostOnce(t.Context(), &pb.BotInboxItem{
		Recipient: "worker", Sender: "operator", RequestedBy: "user:alice", Kind: pb.InboxKind_INBOX_KIND_TASK,
		Body: "Pinned native review", CorrelationId: ReviewInboxPlanPrefix + "trusted-plan",
		TaskClaims: claims, SharedConversation: new(false), WorkRestrictions: ShadowReviewRestrictions(),
	}, "review-expiry", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	item, err := inbox.Claim(t.Context(), "worker", "lost-pod")
	if err != nil || item == nil {
		t.Fatalf("claim: %v, %v", item, err)
	}
	created, err := tasks.CreateTaskApproval(t.Context(), &pb.CreateTaskApprovalRequest{Owner: "user:alice", Actor: "bot:worker", Inbox: item})
	if err != nil {
		t.Fatal(err)
	}
	r := created.Record
	if test.checkpoint {
		r = claimApprovalTask(t, tasks, approveTask(t, tasks, pauseTask(t, tasks, r)))
	}
	now := r.ClaimExpiresAt.AsTime().Add(time.Second)
	if test.expiredCheckpoint {
		now = r.ExpiresAt.AsTime().Add(time.Second)
	}
	tasks.now = func() time.Time { return now }
	read := func() *pb.TaskApprovalRecord {
		t.Helper()
		if list {
			page, err := tasks.ListTaskApproval(t.Context(), &pb.ListTaskApprovalRequest{Owner: r.Owner})
			if err != nil || len(page.GetRecords()) != 1 {
				t.Fatalf("list: %v, %v", page, err)
			}
			return page.Records[0]
		}
		got, err := tasks.GetTaskApproval(t.Context(), &pb.GetTaskApprovalRequest{Id: r.Id, Owner: r.Owner})
		if err != nil {
			t.Fatal(err)
		}
		return got.Record
	}
	got := read()
	if (test.checkpoint && !test.expiredCheckpoint) || test.expired || test.contract < contractTaskRestart {
		if got.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_OUTCOME_UNKNOWN || len(got.Restarts) != 0 || got.Recoverable != test.checkpoint {
			t.Fatalf("ordinary recovery behaviour changed: %v", got)
		}
		return
	}
	if got.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_READY || len(got.Restarts) != 1 || got.Recoverable {
		t.Fatalf("expired shadow task exposed an approval: %v", got)
	}
	pending, err := inbox.Get(t.Context(), "worker", item.Id)
	if err != nil || pending.GetStatus() != pb.InboxStatus_INBOX_STATUS_PENDING || pending.GetTaskId() != r.Id {
		t.Fatalf("inbox was not requeued: %v, %v", pending, err)
	}
	if again := read(); again.Revision != got.Revision || len(again.Restarts) != 1 {
		t.Fatalf("repeat read restarted twice: %v", again)
	}
	if _, err := tasks.FinishTaskApproval(t.Context(), &pb.FinishTaskApprovalRequest{
		Id: r.Id, Owner: r.Owner, Actor: r.Actor, Revision: r.Revision, ClaimToken: r.ClaimedBy,
	}); status.Code(err) != codes.Aborted {
		t.Fatalf("lost pod was not fenced: %v", err)
	}
}

func TestShadowReviewCeilingRequiresExactReadToolNames(t *testing.T) {
	for _, test := range []struct {
		name string
		work *pb.WorkRestrictions
		want bool
	}{
		{name: "native", work: ShadowReviewRestrictions(), want: true},
		{name: "absent"},
		{name: "nil ceiling", work: &pb.WorkRestrictions{Ceilings: []*pb.ToolCeiling{nil}}},
		{name: "empty ceiling", work: &pb.WorkRestrictions{Ceilings: []*pb.ToolCeiling{{}}}},
		{name: "tool wildcard", work: &pb.WorkRestrictions{Ceilings: []*pb.ToolCeiling{{Allow: []string{"github_*"}}}}},
		{name: "risk tier", work: &pb.WorkRestrictions{Ceilings: []*pb.ToolCeiling{{Allow: []string{"reversible"}}}}},
		{name: "mixed ceiling", work: &pb.WorkRestrictions{Ceilings: []*pb.ToolCeiling{{Allow: []string{"github_file", "shell_command"}}}}},
		{name: "intersected ceiling", work: &pb.WorkRestrictions{Ceilings: []*pb.ToolCeiling{{Allow: []string{"github_file"}}, {Allow: []string{"reversible"}}}}, want: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := shadowReviewReadOnly(test.work); got != test.want {
				t.Fatalf("shadowReviewReadOnly = %t, want %t", got, test.want)
			}
		})
	}
	first := ShadowReviewRestrictions()
	first.Ceilings[0].Allow[0] = "shell_command"
	if strings.Contains(strings.Join(ShadowReviewRestrictions().Ceilings[0].Allow, ","), "shell_command") {
		t.Fatal("a caller changed the shared shadow allow list")
	}
}
