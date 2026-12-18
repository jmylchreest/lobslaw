package readiness

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/github"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type dispatchState struct {
	obs       *pb.ReviewObservation
	receipts  []*pb.ReviewReceipt
	decisions []*pb.ReviewDecision
	now       time.Time
	fail      error
	heads     []*pb.ReviewHeadEntry
	// historyOff models a store below contract 14.
	historyOff bool
	headsErr   error
	// keyed receipts answer a read for exactly that key; every other key sees receipts.
	keyed       map[memory.ReviewKey][]*pb.ReviewReceipt
	keyedErrors map[memory.ReviewKey]error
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
		if old.SliceId == r.SliceId && old.TaskRestartCount == r.TaskRestartCount {
			return old, nil
		}
	}
	s.receipts = append(s.receipts, r)
	return r, nil
}
func (s *dispatchState) ReviewHistoryActive() bool { return !s.historyOff }
func (s *dispatchState) PRHeads(context.Context, string, string, string, uint64) iter.Seq2[*pb.ReviewHeadEntry, error] {
	return func(yield func(*pb.ReviewHeadEntry, error) bool) {
		if s.headsErr != nil {
			yield(nil, s.headsErr)
			return
		}
		for _, h := range s.heads {
			if !yield(h, nil) {
				return
			}
		}
	}
}
func (s *dispatchState) Receipts(_ context.Context, key memory.ReviewKey) iter.Seq2[*pb.ReviewReceipt, error] {
	list := s.receipts
	if v, ok := s.keyed[key]; ok {
		list = v
	}
	return func(yield func(*pb.ReviewReceipt, error) bool) {
		if err := s.keyedErrors[key]; err != nil {
			yield(nil, err)
			return
		}
		for _, r := range list {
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
	items    map[string]*pb.BotInboxItem
	admitted map[string]bool
	posts    int
}

func (i *dispatchInbox) ReviewInboxAdmitted(_, id string) (bool, error) { return i.admitted[id], nil }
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
	i.admitted[id] = true
	i.posts++
	return v, nil
}
func dispatchFixture() (Dispatcher, DispatchInput, *fakeReader, *dispatchState, *dispatchInbox) {
	pr := pullRequest(headB, baseSHA, "main", new(false))
	pr.Files = []github.ChangedFile{{Filename: "a.go", Status: "modified"}}
	pr.ChangedFiles = 1
	rd := &fakeReader{prs: []github.PullRequest{pr}, runs: github.CheckRuns{CheckRuns: []github.CheckRun{{ID: 1, Name: "ci", Status: "completed", Conclusion: "success", StartedAt: at(-time.Hour)}}}}
	st := &dispatchState{now: t0}
	inbox := &dispatchInbox{items: map[string]*pb.BotInboxItem{}, admitted: map[string]bool{}}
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
				plan, err = ParsePlan([]byte(strings.TrimPrefix(item.CorrelationId, memory.ReviewInboxPlanPrefix)))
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

func TestDispatcherBudgetsRenderedPlansBeforeEligibility(t *testing.T) {
	for _, rulesFit := range []bool{true, false} {
		t.Run(fmt.Sprint(rulesFit), func(t *testing.T) {
			d, in, rd, st, inbox := dispatchFixture()
			in.Responsibility.QuietPeriod = nil
			in.Responsibility.SlicePolicy.MaxFilesPerSlice = 80
			pr := &rd.prs[0]
			pr.Files = nil
			for i := range 80 {
				pr.Files = append(pr.Files, github.ChangedFile{Filename: fmt.Sprintf("%03d-%s.go", i, strings.Repeat("a", 240)), Status: "modified"})
			}
			pr.ChangedFiles = len(pr.Files)
			if !rulesFit {
				for i := range MaxRulesPaths - 1 {
					in.RulesPaths = append(in.RulesPaths, fmt.Sprintf("rules/%03d-%s.md", i, strings.Repeat("a", 260)))
				}
			}
			out, err := d.Run(t.Context(), in)
			if !rulesFit {
				if err == nil || len(st.decisions) != 1 || st.decisions[0].Eligible || inbox.posts != 0 {
					t.Fatalf("oversize rules were admitted: %v", err)
				}
				return
			}
			if err != nil || !out.Decision.Eligible || inbox.posts != 2 {
				t.Fatalf("plan was not split and queued: %+v, %v", out, err)
			}
			covered := 0
			for _, item := range inbox.items {
				if err := memory.ValidateInboxDraft(item); err != nil {
					t.Fatal(err)
				}
				p, err := ParsePlan([]byte(strings.TrimPrefix(item.CorrelationId, memory.ReviewInboxPlanPrefix)))
				if err != nil {
					t.Fatal(err)
				}
				covered += len(p.Head)
			}
			if covered != len(pr.Files) {
				t.Fatalf("split lost coverage: %d of %d", covered, len(pr.Files))
			}
		})
	}
}

func TestDispatcherKeepsRetiredSlicesAndHonoursNewerPins(t *testing.T) {
	d, in, rd, st, inbox := dispatchFixture()
	in.Responsibility.QuietPeriod = nil
	in.Responsibility.SlicePolicy.Perspectives = []string{"quality", "security", "tests"}
	if _, err := d.Run(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	for id := range inbox.items {
		delete(inbox.items, id)
		break
	}
	for _, item := range inbox.items {
		item.TaskId = "task-1"
	}
	d.Task = func(context.Context, string, string) (*pb.TaskApprovalRecord, error) {
		return &pb.TaskApprovalRecord{Id: "task-1", Owner: in.Responsibility.Owner, State: pb.TaskApprovalState_TASK_APPROVAL_STATE_COMPLETED}, nil
	}
	pr := rd.prs[0]
	moved := pr
	moved.Head.SHA = headA
	rd.prs, rd.prCalls = []github.PullRequest{pr, pr, pr, moved}, 0
	out, err := d.Run(t.Context(), in)
	if err != nil || out.Decision.Eligible || inbox.posts != 2 || len(st.receipts) != 1 || st.receipts[0].GetStatus() != pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_PARTIAL {
		t.Fatalf("moved head did not hold: %+v, %v, posts %d", out, err, inbox.posts)
	}
	rd.prs, rd.prCalls = []github.PullRequest{pr}, 0
	if _, err := d.Run(t.Context(), in); err != nil || inbox.posts != 3 || len(inbox.items) != 2 {
		t.Fatalf("unchanged pins should queue only the remaining slice: %v, posts %d", err, inbox.posts)
	}
}

func TestDispatcherRevisionWidthDoesNotChangeAdmittedSlices(t *testing.T) {
	d, in, rd, _, inbox := dispatchFixture()
	in.Responsibility.QuietPeriod = nil
	in.Responsibility.Revision = 9
	in.Responsibility.SlicePolicy.MaxFilesPerSlice = 80
	pr := &rd.prs[0]
	pr.Files = nil
	for i := range 80 {
		pr.Files = append(pr.Files, github.ChangedFile{Filename: fmt.Sprintf("%03d-%s.go", i, strings.Repeat("a", 180)), Status: "modified"})
	}
	pr.ChangedFiles = len(pr.Files)
	key := memory.ReviewKey{Owner: in.Responsibility.Owner, BotID: in.Responsibility.BotId, Repository: in.Repository, PRNumber: in.PR, HeadSHA: headB, BaseSHA: baseSHA, ProfileSkill: in.Responsibility.ProfileSkill, ProfileVersion: in.Responsibility.ProfileVersion}
	input := PlanInput{Key: key, Revision: 9, Slices: in.Responsibility.SlicePolicy, Files: pr.Files, RulesPaths: in.RulesPaths}
	promptBytes := func() int {
		plans, err := PlanSlices(input)
		if err != nil || len(plans) != 1 {
			t.Fatalf("expected one unbudgeted slice: %v", err)
		}
		p := plans[0]
		encoded, err := p.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		return len(dispatchPrompt(p, string(encoded)))
	}
	needed := memory.MaxInboxBody - promptBytes()
	if needed <= 0 {
		t.Fatal("expected room to pad fixture paths")
	}
	for i := range pr.Files {
		add := needed / len(pr.Files)
		if i < needed%len(pr.Files) {
			add++
		}
		pr.Files[i].Filename += strings.Repeat("a", add)
	}
	if got := promptBytes(); got != memory.MaxInboxBody {
		t.Fatalf("fixture at revision 9 renders %d bytes", got)
	}
	if _, err := d.Run(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	admitted := inbox.posts
	if admitted == 0 {
		t.Fatal("no slices admitted")
	}
	in.Responsibility.Revision = 10
	if _, err := d.Run(t.Context(), in); err != nil || inbox.posts != admitted {
		t.Fatalf("revision change queued replacement coverage: %v, posts %d → %d", err, admitted, inbox.posts)
	}
}

func TestDispatcherRecordsAHoldWhenAPullRequestCannotBePlanned(t *testing.T) {
	token := "ghp_" + strings.Repeat("A", 20)
	for _, tc := range []struct {
		name  string
		mod   func(*fakeReader)
		hold  string
		cause error
	}{
		{"uncoverable path", func(rd *fakeReader) { rd.prs[0].Files[0].Filename = "src/" + token + ".go" }, string(HoldUnknownEvidence), ErrPlanUncoverable},
		{"truncated files", func(rd *fakeReader) { rd.prs[0].Truncated = true }, string(HoldTruncated), ErrPlanIncomplete},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, in, rd, st, inbox := dispatchFixture()
			in.Responsibility.QuietPeriod = nil
			tc.mod(rd)
			_, err := d.Run(t.Context(), in)
			if !errors.Is(err, tc.cause) {
				t.Fatalf("planning error lost: %v", err)
			}
			if st.obs == nil || len(st.decisions) != 1 || st.decisions[0].Eligible || len(st.decisions[0].Holds) != 1 || st.decisions[0].Holds[0] != tc.hold || inbox.posts != 0 {
				t.Fatalf("no typed hold recorded: obs=%v decisions=%v", st.obs, st.decisions)
			}
			if strings.Contains(fmt.Sprint(st.decisions, st.obs), token) {
				t.Fatal("the raw path reached the decision record")
			}
		})
	}
}

func restartDispatchRaft(t *testing.T) (*memory.RaftNode, *memory.Store) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.OpenStore(filepath.Join(dir, "state.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	_, transport := raft.NewInmemTransport("review-restart")
	node, err := memory.NewRaft(memory.RaftConfig{
		NodeID: "review-restart", LocalAddr: "review-restart", DataDir: dir, Bootstrap: true, Transport: transport,
	}, memory.NewFSM(store))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = node.Shutdown() })
	if err := node.WaitForLeader(ctx, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	memorytest.ActivateContracts(t, node, 15)
	return node, store
}

func TestDispatcherHarvestsRestartedSlice(t *testing.T) {
	ctx := t.Context()
	node, store := restartDispatchRaft(t)
	d, in, _, state, _ := dispatchFixture()
	in.Responsibility.QuietPeriod = nil
	bot, owner := in.Responsibility.BotId, in.Responsibility.Owner
	if _, err := memory.NewBotService(node, store).Put(ctx, &pb.BotRecord{Id: bot, Owner: owner, Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	tasks, err := memory.NewTaskApprovalStore(node, store)
	if err != nil {
		t.Fatal(err)
	}
	inbox := memory.NewInboxService(node, store, 0)
	d.Inbox = inbox
	d.Task = func(ctx context.Context, owner, id string) (*pb.TaskApprovalRecord, error) {
		got, err := tasks.GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Owner: owner, Id: id})
		return got.GetRecord(), err
	}
	if _, err := d.Run(ctx, in); err != nil {
		t.Fatal(err)
	}
	claim, err := inbox.Claim(ctx, bot, "runner")
	if err != nil || claim == nil {
		t.Fatalf("dispatch claim = %v, %v", claim, err)
	}
	plan, err := ParsePlan([]byte(strings.TrimPrefix(claim.CorrelationId, memory.ReviewInboxPlanPrefix)))
	if err != nil {
		t.Fatal(err)
	}
	initial, err := tasks.CreateTaskApproval(ctx, &pb.CreateTaskApprovalRequest{Owner: owner, Actor: "bot:" + bot, Inbox: claim})
	if err != nil {
		t.Fatal(err)
	}
	failed, err := tasks.FinishTaskApproval(ctx, &pb.FinishTaskApprovalRequest{
		Id: initial.Record.Id, Owner: owner, Actor: initial.Record.Actor, Revision: initial.Record.Revision,
		ClaimToken: initial.Record.ClaimedBy, OutcomeUnknown: true, Result: "provider failed before checkpoint",
	})
	if err != nil {
		t.Fatal(err)
	}
	waiting := initial.Inbox
	if _, err := inbox.Resolve(ctx, bot, waiting.Id, memory.InboxOutcome{
		ClaimRevision: waiting.Revision, Claimer: waiting.ClaimedBy, Err: errors.New("uncertain"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Run(ctx, in); err != nil {
		t.Fatal(err)
	}
	if len(state.receipts) != 1 || state.receipts[0].Status != pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_UNCERTAIN {
		t.Fatalf("missing initial uncertainty receipt: %v", state.receipts)
	}

	queued, err := tasks.RestartTaskApproval(ctx, &pb.RestartTaskApprovalRequest{
		Id: failed.Record.Id, Owner: owner, Revision: failed.Record.Revision, AcknowledgeDuplicateRisk: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Run(ctx, in); err != nil || len(state.receipts) != 1 {
		t.Fatalf("harvested queued work: %v, %v", state.receipts, err)
	}
	claim, err = inbox.Claim(ctx, bot, "runner")
	if err != nil || claim.GetId() != waiting.Id {
		t.Fatalf("restart claim = %v, %v", claim, err)
	}
	running, err := tasks.ClaimTaskApproval(ctx, &pb.ClaimTaskApprovalRequest{
		Id: queued.Record.Id, Owner: owner, Actor: queued.Record.Actor, Revision: queued.Record.Revision, ClaimedInbox: claim,
	})
	if err != nil {
		t.Fatal(err)
	}
	r := running.Record
	evidence := completedTask(plan, allReads(plan)...)
	finished, err := tasks.FinishTaskApproval(ctx, &pb.FinishTaskApprovalRequest{
		Id: r.Id, Owner: owner, Actor: r.Actor, Revision: r.Revision, ClaimToken: r.ClaimedBy,
		Result: "review complete", Receipts: evidence.Receipts, Transcript: evidence.Transcript,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inbox.Resolve(ctx, bot, waiting.Id, memory.InboxOutcome{
		ClaimRevision: running.Inbox.Revision, Claimer: running.Inbox.ClaimedBy, Result: finished.Record.Result,
	}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := d.Run(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	assertRestartedSliceHarvest(t, state.receipts, inbox, bot, initial.Record.Id, waiting.Id)
}

func assertRestartedSliceHarvest(t *testing.T, receipts []*pb.ReviewReceipt, inbox *memory.InboxService, bot, taskID, inboxID string) {
	t.Helper()
	if len(receipts) != 3 || receipts[1].TaskId != taskID || receipts[1].InboxId != inboxID ||
		receipts[1].TaskRestartCount != 1 || !headMarker(receipts[2]) {
		t.Fatalf("restart result not harvested for original slice: %v", receipts)
	}
	items, err := inbox.List(t.Context(), bot, memory.InboxFilter{})
	if err != nil || len(items) != 1 || items[0].Status != pb.InboxStatus_INBOX_STATUS_DONE {
		t.Fatalf("dispatch duplicated the restarted inbox item: %v, %v", items, err)
	}
}
