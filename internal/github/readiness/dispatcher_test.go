package readiness

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/github"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type dispatchState struct {
	obs       *pb.ReviewObservation
	receipts  []*pb.ReviewReceipt
	decisions []*pb.ReviewDecision
	now       time.Time
	fail      error
}

func (s *dispatchState) Observe(_ context.Context, o *pb.ReviewObservation) (*pb.ReviewObservation, error) {
	if s.fail != nil {
		return nil, s.fail
	}
	if s.obs == nil {
		s.obs = proto.Clone(o).(*pb.ReviewObservation)
		s.obs.FirstSeenAt = timestamppb.New(s.now)
	}
	return s.obs, nil
}
func (s *dispatchState) PutReceipt(_ context.Context, r *pb.ReviewReceipt) (*pb.ReviewReceipt, error) {
	for _, old := range s.receipts {
		if old.SliceId == r.SliceId {
			return old, nil
		}
	}
	s.receipts = append(s.receipts, r)
	return r, nil
}
func (s *dispatchState) Receipts(context.Context, memory.ReviewKey) iter.Seq2[*pb.ReviewReceipt, error] {
	return func(yield func(*pb.ReviewReceipt, error) bool) {
		for _, r := range s.receipts {
			if !yield(r, nil) {
				return
			}
		}
	}
}
func (s *dispatchState) AppendDecision(_ context.Context, d *pb.ReviewDecision) error {
	s.decisions = append(s.decisions, d)
	return s.fail
}

type dispatchInbox struct {
	items map[string]*pb.BotInboxItem
	posts int
}

func (i *dispatchInbox) Get(_ context.Context, bot, id string) (*pb.BotInboxItem, error) {
	v, ok := i.items[id]
	if !ok {
		return nil, memory.ErrInboxNotFound
	}
	return v, nil
}
func (i *dispatchInbox) PostOnce(_ context.Context, v *pb.BotInboxItem, id string, at time.Time) (*pb.BotInboxItem, error) {
	if old := i.items[id]; old != nil {
		return old, nil
	}
	v = proto.Clone(v).(*pb.BotInboxItem)
	v.Id = id
	v.CreatedAt = timestamppb.New(at)
	i.items[id] = v
	i.posts++
	return v, nil
}
func dispatchFixture() (Dispatcher, DispatchInput, *fakeReader, *dispatchState, *dispatchInbox) {
	pr := pullRequest(headB, baseSHA, "main", new(false))
	pr.Files = []github.ChangedFile{{Filename: "a.go", Status: "modified"}}
	pr.ChangedFiles = 1
	rd := &fakeReader{prs: []github.PullRequest{pr}, runs: github.CheckRuns{CheckRuns: []github.CheckRun{{ID: 1, Name: "ci", Status: "completed", Conclusion: "success", StartedAt: at(-time.Hour)}}}}
	st := &dispatchState{now: t0}
	inbox := &dispatchInbox{items: map[string]*pb.BotInboxItem{}}
	in := DispatchInput{Responsibility: &pb.ReviewResponsibility{Id: "review", Owner: "user:owner", BotId: "flint", Repositories: []string{"acme/app"}, ProfileSkill: "pr-review", ProfileVersion: "1.0.2", Mode: pb.ReviewMode_REVIEW_MODE_SHADOW, QuietPeriod: durationpb.New(30 * time.Minute), SlicePolicy: &pb.ReviewSlicePolicy{Perspectives: []string{"security"}}}, Repository: "acme/app", PR: 7, ReviewerLogin: reviewer, RulesPaths: []string{"docs/dev/README.md"}, Claims: &pb.Claims{UserId: "owner"}}
	d := Dispatcher{Reader: rd, State: st, Inbox: inbox, Active: func() bool { return true }, Now: func() time.Time { return st.now }, Task: func(context.Context, string, string) (*pb.TaskApprovalRecord, error) {
		return nil, errors.New("task unavailable")
	}}
	return d, in, rd, st, inbox
}
func TestDispatcherQuietPeriodAndReplay(t *testing.T) {
	d, in, _, st, inbox := dispatchFixture()
	first, err := d.Run(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if first.Decision.Eligible || inbox.posts != 0 {
		t.Fatal("quiet period did not hold")
	}
	seen := st.obs.FirstSeenAt.AsTime()
	st.now = st.now.Add(time.Hour)
	second, err := d.Run(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !second.Decision.Eligible || inbox.posts != 1 {
		t.Fatalf("no eligible dispatch: %+v posts=%d", second, inbox.posts)
	}
	if _, err := d.Run(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if inbox.posts != 1 || !st.obs.FirstSeenAt.AsTime().Equal(seen) {
		t.Fatal("replay duplicated work or reset quiet period")
	}
	for _, item := range inbox.items {
		if !item.UntrustedExposure || !item.ExposureClassified || item.GetSharedConversation() {
			t.Fatal("unsafe task audience")
		}
		if len(item.WorkRestrictions.GetCeilings()) == 0 {
			t.Fatal("missing read-only tool ceiling")
		}
	}
}
func TestDispatcherFailsClosed(t *testing.T) {
	for _, kind := range []string{"contract", "active", "repository", "author", "truncated", "stale", "unknown", "store"} {
		t.Run(kind, func(t *testing.T) {
			d, in, rd, st, inbox := dispatchFixture()
			in.Responsibility.QuietPeriod = nil
			switch kind {
			case "contract":
				d.Active = func() bool { return false }
			case "active":
				in.Responsibility.Mode = pb.ReviewMode_REVIEW_MODE_ACTIVE
			case "repository":
				in.Repository = "other/repo"
			case "author":
				in.Responsibility.AuthorInclude = []string{"someone-else"}
			case "truncated":
				rd.prs[0].Truncated = true
			case "stale":
				rd.prs = append(rd.prs, rd.prs[0])
				rd.prs[1].Head.SHA = headA
			case "unknown":
				rd.errs = map[string]error{"runs": errors.New("denied")}
			case "store":
				st.fail = errors.New("no quorum")
			}
			_, _ = d.Run(t.Context(), in)
			if inbox.posts != 0 {
				t.Fatalf("%s dispatched work", kind)
			}
		})
	}
}
func TestDispatcherHarvestsUncertainTaskWithoutRequeue(t *testing.T) {
	d, in, _, st, inbox := dispatchFixture()
	in.Responsibility.QuietPeriod = nil
	if _, err := d.Run(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	for _, item := range inbox.items {
		item.TaskId = "task"
	}
	d.Task = func(_ context.Context, owner, id string) (*pb.TaskApprovalRecord, error) {
		return &pb.TaskApprovalRecord{Id: id, Owner: owner, State: pb.TaskApprovalState_TASK_APPROVAL_STATE_OUTCOME_UNKNOWN}, nil
	}
	if _, err := d.Run(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if len(st.receipts) != 1 || st.receipts[0].Status != pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_UNCERTAIN || inbox.posts != 1 {
		t.Fatalf("uncertain work was lost or requeued: %+v", st.receipts)
	}
}

func TestDispatcherCompletionRequiresRecordedReadsAndFinalPins(t *testing.T) {
	for _, missing := range []bool{true, false} {
		t.Run(fmt.Sprint(missing), func(t *testing.T) {
			d, in, _, st, inbox := dispatchFixture()
			in.Responsibility.QuietPeriod = nil
			if _, err := d.Run(t.Context(), in); err != nil {
				t.Fatal(err)
			}
			var plan Plan
			for _, item := range inbox.items {
				item.TaskId = "task-1"
				var err error
				plan, err = ParsePlan([]byte(item.CorrelationId))
				if err != nil {
					t.Fatal(err)
				}
			}
			d.Task = func(context.Context, string, string) (*pb.TaskApprovalRecord, error) {
				reads := allReads(plan)
				if missing {
					reads = reads[:1]
				}
				return completedTask(plan, reads...), nil
			}
			out, err := d.Run(t.Context(), in)
			if err != nil {
				t.Fatal(err)
			}
			_, complete := HeadReviewed(plan.ReviewKey(), []string{plan.SliceID}, st.receipts)
			if complete == missing {
				t.Fatalf("coverage not reflected in head completion: %+v", st.receipts)
			}
			if !missing && out.Decision.Eligible {
				t.Fatal("already reviewed head remains eligible")
			}
			if inbox.posts != 1 {
				t.Fatal("terminal work duplicated")
			}
		})
	}
}

func TestDispatcherBoundsQueueAndRefusesTamperedBinding(t *testing.T) {
	d, in, rd, _, inbox := dispatchFixture()
	in.Responsibility.QuietPeriod = nil
	in.Responsibility.SlicePolicy.Perspectives = []string{"quality", "security", "tests"}
	out, err := d.Run(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Queued) != MaxDispatchPerRun {
		t.Fatalf("unexpected queue bound: %d", len(out.Queued))
	}
	if _, err := d.Run(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if inbox.posts != 3 {
		t.Fatal("remaining slices not admitted")
	}
	for _, item := range inbox.items {
		item.CorrelationId = "{}"
		break
	}
	before := inbox.posts
	rd.prCalls = 0
	if _, err := d.Run(t.Context(), in); err == nil {
		t.Fatal("tampered inbox association accepted")
	}
	if inbox.posts != before {
		t.Fatal("work posted after a tampered binding")
	}
}

func TestShadowCeilingForbidsWritesDelegationAndShell(t *testing.T) {
	ctx := turn.WithRestrictions(t.Context(), shadowRestrictions())
	for _, name := range []string{"github_review", "github_comment", "github_merge", "shell_command", "ask_bot", "bot_message", "email_send"} {
		if turn.CeilingRefusal(ctx, name, types.RiskReversible) == "" {
			t.Fatalf("shadow task admitted %s", name)
		}
	}
	if turn.CeilingRefusal(ctx, "github_file", types.RiskReversible) != "" {
		t.Fatal("pinned file reads blocked")
	}
}
