package readiness

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/jmylchreest/lobslaw/internal/github"
	"github.com/jmylchreest/lobslaw/internal/memory"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

type listing struct {
	prs       github.PullRequests
	err       error
	calls     int
	lastState string
}

type fakeLister map[string]*listing

func (f fakeLister) PullRequests(_ context.Context, owner, repo, state string) (github.PullRequests, error) {
	l := f[owner+"/"+repo]
	if l == nil {
		return github.PullRequests{}, errors.New("repository not listed")
	}
	l.calls++
	l.lastState = state
	return l.prs, l.err
}

func summaries(authors map[int]string) github.PullRequests {
	var out github.PullRequests
	for n, login := range authors {
		pr := github.PullRequestSummary{Number: n}
		pr.User.Login = login
		out.PullRequests = append(out.PullRequests, pr)
	}
	// Map order is random; the listing order must not matter.
	slices.SortFunc(out.PullRequests, func(a, b github.PullRequestSummary) int { return b.Number - a.Number })
	return out
}

// demandDispatcher admits up to the budget from a per-PR demand and defers the rest.
type demandDispatcher struct {
	want    map[string]int
	calls   []string
	budgets []int
	fail    map[string]error
}

func (d *demandDispatcher) Run(_ context.Context, in DispatchInput) (DispatchResult, error) {
	key := fmt.Sprintf("%s#%d", in.Repository, in.PR)
	d.calls = append(d.calls, key)
	d.budgets = append(d.budgets, *in.SliceBudget)
	if err := d.fail[key]; err != nil {
		return DispatchResult{}, err
	}
	n := min(d.want[key], *in.SliceBudget)
	var res DispatchResult
	for range n {
		res.Queued = append(res.Queued, key)
	}
	d.want[key] -= n
	res.Deferred = d.want[key]
	return res, nil
}

func discoveryFixture(repos ...string) (Discovery, DiscoveryInput) {
	r := &pb.ReviewResponsibility{Id: "rr-x", Owner: "user:owner", BotId: "flint", Repositories: repos, Mode: pb.ReviewMode_REVIEW_MODE_SHADOW, QuietPeriod: durationpb.New(time.Minute)}
	return Discovery{Active: func() bool { return true }}, DiscoveryInput{Responsibility: r, ReviewerLogin: reviewer, RulesPaths: []string{"docs/rules.md"}, Claims: &pb.Claims{UserId: "owner"}}
}

func TestDiscoveryIncompleteListingMakesNoPullRequestEligible(t *testing.T) {
	truncated := summaries(map[int]string{1: "alice"})
	truncated.Truncated = true
	for name, bad := range map[string]*listing{"truncated": {prs: truncated}, "failed": {err: errors.New("403")}} {
		t.Run(name, func(t *testing.T) {
			d, in := discoveryFixture("acme/a", "acme/b")
			disp := &demandDispatcher{want: map[string]int{"acme/a#1": 1, "acme/b#2": 1}}
			d.Dispatcher = disp
			d.Lister = fakeLister{"acme/a": bad, "acme/b": {prs: summaries(map[int]string{2: "bob"})}}
			out, err := d.Run(t.Context(), in)
			if err == nil || !slices.Equal(out.Incomplete, []string{"acme/a"}) {
				t.Fatalf("incomplete repository not reported: %+v %v", out, err)
			}
			if slices.Contains(disp.calls, "acme/a#1") {
				t.Fatalf("a pull request from an incomplete listing was dispatched: %v", disp.calls)
			}
			if !slices.Equal(disp.calls, []string{"acme/b#2"}) || !strings.Contains(out.Summary(), "incomplete listing, nothing considered from: acme/a") {
				t.Fatalf("complete repository blocked or outcome silent: %v %q", disp.calls, out.Summary())
			}
		})
	}
}

func TestDiscoveryAuthorFiltersApplyBeforeDispatch(t *testing.T) {
	d, in := discoveryFixture("acme/a")
	d.Lister = fakeLister{"acme/a": {prs: summaries(map[int]string{1: "Alice", 2: "bob", 3: "carol", 4: ""})}}
	disp := &demandDispatcher{want: map[string]int{}}
	d.Dispatcher = disp
	in.Responsibility.AuthorInclude, in.Responsibility.AuthorExclude = []string{"alice", "bob"}, []string{"BOB"}
	out, err := d.Run(t.Context(), in)
	if err != nil || !slices.Equal(disp.calls, []string{"acme/a#1"}) || out.Candidates != 1 {
		t.Fatalf("filter wrong: %v %+v %v", disp.calls, out, err)
	}
	in.Responsibility.AuthorInclude, in.Responsibility.AuthorExclude = nil, []string{"alice"}
	disp.calls = nil
	if _, err = d.Run(t.Context(), in); err != nil || !slices.Equal(disp.calls, []string{"acme/a#2", "acme/a#3"}) {
		t.Fatalf("exclude-only filter wrong: %v %v", disp.calls, err)
	}
}

func TestDiscoveryListsOpenOnlyAndRefusesActiveAndDormant(t *testing.T) {
	d, in := discoveryFixture("acme/a")
	l := &listing{prs: summaries(map[int]string{1: "alice"})}
	d.Lister = fakeLister{"acme/a": l}
	d.Dispatcher = &demandDispatcher{want: map[string]int{}}
	if _, err := d.Run(t.Context(), in); err != nil || l.lastState != "open" {
		t.Fatalf("state %q %v", l.lastState, err)
	}
	l.calls = 0
	active := proto.Clone(in.Responsibility).(*pb.ReviewResponsibility)
	active.Mode = pb.ReviewMode_REVIEW_MODE_ACTIVE
	in.Responsibility = active
	if _, err := d.Run(t.Context(), in); err == nil || l.calls != 0 {
		t.Fatalf("active responsibility was listed or accepted: calls=%d err=%v", l.calls, err)
	}
	in.Responsibility.Mode = pb.ReviewMode_REVIEW_MODE_SHADOW
	d.Active = func() bool { return false }
	if _, err := d.Run(t.Context(), in); err == nil || l.calls != 0 {
		t.Fatalf("dormant contract listed anything: calls=%d err=%v", l.calls, err)
	}
	d.Active = func() bool { return true }
	in.RulesPaths = nil
	if _, err := d.Run(t.Context(), in); err == nil || l.calls != 0 {
		t.Fatalf("missing rules accepted: calls=%d err=%v", l.calls, err)
	}
}

func numbered(n int) map[int]string {
	out := make(map[int]string, n)
	for i := 1; i <= n; i++ {
		out[i] = "alice"
	}
	return out
}

func TestDiscoveryRotationIsDeterministicFairAndBounded(t *testing.T) {
	const prs = 20
	run := func() (windows [][]string, queued []int) {
		d, in := discoveryFixture("acme/b", "acme/a")
		d.Lister = fakeLister{"acme/a": {prs: summaries(numbered(prs / 2))}, "acme/b": {prs: summaries(numbered(prs / 2))}}
		disp := &demandDispatcher{want: map[string]int{}}
		d.Dispatcher = disp
		for range 6 {
			disp.calls = nil
			out, err := d.Run(t.Context(), in)
			if err != nil || len(out.Queued) > MaxDispatchPerRun || out.Visited > MaxDiscoveredPRsPerRun {
				t.Fatalf("bound broken: %+v %v", out, err)
			}
			windows = append(windows, slices.Clone(disp.calls))
			queued = append(queued, len(out.Queued))
			in.Cursor = out.Cursor
		}
		return windows, queued
	}
	first, _ := run()
	second, _ := run()
	if !slices.EqualFunc(first, second, slices.Equal) {
		t.Fatal("windows differ between identical runs")
	}
	seen := map[string]int{}
	for _, w := range first[:3] {
		for _, k := range w {
			seen[k]++
		}
	}
	if len(seen) != prs {
		t.Fatalf("a pull request was not reached within one rotation of three firings: %d of %d", len(seen), prs)
	}
	if first[0][0] != "acme/a#1" || first[0][MaxDiscoveredPRsPerRun-1] != "acme/a#8" || first[1][0] != "acme/a#9" || first[2][0] != "acme/b#7" || first[2][len(first[2])-1] != "acme/b#10" {
		t.Fatalf("order is not repository then number: %v", first[:3])
	}
	if first[3][0] != "acme/a#1" {
		t.Fatalf("rotation did not wrap: %v", first[3])
	}
}

func TestDiscoveryBudgetNeverSkipsAPullRequestThatWantsSlices(t *testing.T) {
	d, in := discoveryFixture("acme/a")
	d.Lister = fakeLister{"acme/a": {prs: summaries(numbered(5))}}
	// The first and third pull requests each need more slices than one firing may admit.
	disp := &demandDispatcher{want: map[string]int{"acme/a#1": 3, "acme/a#3": 3}}
	d.Dispatcher = disp
	var admitted []string
	for i := range 8 {
		out, err := d.Run(t.Context(), in)
		if err != nil || len(out.Queued) > MaxDispatchPerRun || out.Visited == 0 {
			t.Fatalf("firing %d broke the slice bound: %+v %v", i, out, err)
		}
		admitted = append(admitted, out.Queued...)
		in.Cursor = out.Cursor
	}
	if len(admitted) != 6 || disp.want["acme/a#1"] != 0 || disp.want["acme/a#3"] != 0 {
		t.Fatalf("a pull request starved: admitted=%v want=%v", admitted, disp.want)
	}
}

// Ported from the security review: one eligible pull request owed many slices must not hide every other pull request.
func TestDiscoveryOneLargePullRequestDoesNotStarveTheRest(t *testing.T) {
	d, in := discoveryFixture("acme/a")
	d.Lister = fakeLister{"acme/a": {prs: summaries(numbered(4))}}
	disp := &demandDispatcher{want: map[string]int{"acme/a#1": 128, "acme/a#3": 2}}
	d.Dispatcher = disp
	visits := map[string]int{}
	served3 := -1
	for i := range 20 {
		disp.calls = nil
		out, err := d.Run(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range slices.Compact(slices.Sorted(slices.Values(disp.calls))) {
			visits[k]++
		}
		if served3 < 0 && disp.want["acme/a#3"] == 0 {
			served3 = i
		}
		in.Cursor = out.Cursor
	}
	for pr := 1; pr <= 4; pr++ {
		if visits[fmt.Sprintf("acme/a#%d", pr)] < 10 {
			t.Fatalf("a pull request was visited too rarely: %v", visits)
		}
	}
	if served3 < 0 || served3 > 2 {
		t.Fatalf("the small pull request waited %d firings behind the large one", served3)
	}
}

func TestDiscoverySharesTheBudgetRoundRobinAndDeterministically(t *testing.T) {
	run := func() (served map[string]int, order []string) {
		d, in := discoveryFixture("acme/a")
		d.Lister = fakeLister{"acme/a": {prs: summaries(numbered(4))}}
		disp := &demandDispatcher{want: map[string]int{"acme/a#1": 9, "acme/a#2": 9, "acme/a#3": 9, "acme/a#4": 9}}
		d.Dispatcher = disp
		served = map[string]int{}
		for i := range 8 {
			out, err := d.Run(t.Context(), in)
			if err != nil || len(out.Queued) != MaxDispatchPerRun {
				t.Fatalf("firing %d: %+v %v", i, out, err)
			}
			for _, k := range out.Queued {
				served[k]++
			}
			order = append(order, out.Queued...)
			in.Cursor = out.Cursor
			if i%2 == 1 {
				for k, n := range served {
					if n != (i+1)/2 {
						t.Fatalf("after firing %d, %s has %d slices: %v", i, k, n, served)
					}
				}
			}
		}
		return served, order
	}
	_, first := run()
	_, second := run()
	if !slices.Equal(first, second) {
		t.Fatalf("round robin is not deterministic: %v vs %v", first, second)
	}
}

func TestDiscoveryLonePullRequestStillGetsTheWholeBudget(t *testing.T) {
	d, in := discoveryFixture("acme/a")
	d.Lister = fakeLister{"acme/a": {prs: summaries(numbered(3))}}
	d.Dispatcher = &demandDispatcher{want: map[string]int{"acme/a#2": 5}}
	out, err := d.Run(t.Context(), in)
	if err != nil || len(out.Queued) != MaxDispatchPerRun || out.Visited != 3 || out.Cursor != "acme/a#3" {
		t.Fatalf("spare budget was wasted: %+v %v", out, err)
	}
}

func TestDiscoveryFullInboxDoesNotStallTheRotation(t *testing.T) {
	d, in := discoveryFixture("acme/a")
	d.Lister = fakeLister{"acme/a": {prs: summaries(numbered(4))}}
	disp := &demandDispatcher{want: map[string]int{"acme/a#2": 4}}
	d.Dispatcher = dispatcherFunc(func(c context.Context, di DispatchInput) (DispatchResult, error) {
		if di.PR == 1 {
			return DispatchResult{Deferred: 3}, memory.ErrInboxFull
		}
		return disp.Run(c, di)
	})
	out, err := d.Run(t.Context(), in)
	if !errors.Is(err, memory.ErrInboxFull) || out.Visited != 4 || len(out.Queued) != MaxDispatchPerRun || out.Cursor != "acme/a#4" {
		t.Fatalf("a failing pull request stalled the others: %+v %v", out, err)
	}
}

func TestDiscoveryFailingPullRequestDoesNotStallTheRotation(t *testing.T) {
	d, in := discoveryFixture("acme/a")
	d.Lister = fakeLister{"acme/a": {prs: summaries(numbered(10))}}
	disp := &demandDispatcher{want: map[string]int{}, fail: map[string]error{"acme/a#2": errors.New("uncoverable")}}
	d.Dispatcher = disp
	out, err := d.Run(t.Context(), in)
	if err == nil || !strings.Contains(err.Error(), "acme/a#2") || out.Cursor != "acme/a#8" {
		t.Fatalf("failure stalled or was hidden: cursor=%q err=%v", out.Cursor, err)
	}
	in.Cursor = out.Cursor
	disp.calls = nil
	if _, err = d.Run(t.Context(), in); err != nil || disp.calls[0] != "acme/a#9" {
		t.Fatalf("rotation did not continue: %v %v", disp.calls, err)
	}
}

func TestDiscoveryStopsWhenTheFiringContextEnds(t *testing.T) {
	d, in := discoveryFixture("acme/a")
	d.Lister = fakeLister{"acme/a": {prs: summaries(numbered(4))}}
	ctx, cancel := context.WithCancel(t.Context())
	disp := &demandDispatcher{want: map[string]int{}}
	d.Dispatcher = dispatcherFunc(func(c context.Context, in DispatchInput) (DispatchResult, error) {
		res, err := disp.Run(c, in)
		cancel()
		return res, err
	})
	out, err := d.Run(ctx, in)
	if !errors.Is(err, context.Canceled) || out.Cursor != "acme/a#1" || len(disp.calls) != 1 {
		t.Fatalf("cursor advanced past unvisited work: %+v %v", out, err)
	}
}

type dispatcherFunc func(context.Context, DispatchInput) (DispatchResult, error)

func (f dispatcherFunc) Run(ctx context.Context, in DispatchInput) (DispatchResult, error) {
	return f(ctx, in)
}

func TestDiscoveryBadCursorRestartsAndStaleCursorMovesOn(t *testing.T) {
	d, in := discoveryFixture("acme/a")
	d.Lister = fakeLister{"acme/a": {prs: summaries(map[int]string{4: "alice", 9: "alice"})}}
	disp := &demandDispatcher{want: map[string]int{}}
	d.Dispatcher = disp
	for cursor, first := range map[string]string{"": "acme/a#4", "junk": "acme/a#4", "acme/a#x": "acme/a#4", "acme/a#4": "acme/a#9", "acme/a#6": "acme/a#9", "acme/a#9": "acme/a#4", "zzz/z#1": "acme/a#4"} {
		disp.calls = nil
		in.Cursor = cursor
		if _, err := d.Run(t.Context(), in); err != nil || disp.calls[0] != first {
			t.Fatalf("cursor %q started at %v, want %s (%v)", cursor, disp.calls, first, err)
		}
	}
}

func TestDiscoveryHandsEachPullRequestToTheRealDispatcherWithoutDuplicates(t *testing.T) {
	disp, in, _, st, inbox := dispatchFixture()
	d := Discovery{Lister: fakeLister{"acme/app": {prs: summaries(map[int]string{7: author})}}, Dispatcher: disp, Active: func() bool { return true }}
	din := DiscoveryInput{Responsibility: in.Responsibility, ReviewerLogin: in.ReviewerLogin, RulesPaths: in.RulesPaths, Claims: in.Claims}
	first, err := d.Run(t.Context(), din)
	if err != nil || inbox.posts != 0 || len(st.decisions) != 1 {
		t.Fatalf("first sighting must hold for the quiet period: %+v posts=%d %v", first, inbox.posts, err)
	}
	st.now = st.now.Add(time.Hour)
	din.Cursor = first.Cursor
	for range 3 {
		out, err := d.Run(t.Context(), din)
		if err != nil {
			t.Fatal(err)
		}
		din.Cursor = out.Cursor
	}
	if inbox.posts != 1 {
		t.Fatalf("retries and replays duplicated dispatch: %d posts", inbox.posts)
	}
	// A fresh firing with no cursor (a leader change) reuses the same deterministic identities.
	din.Cursor = ""
	if _, err = d.Run(t.Context(), din); err != nil || inbox.posts != 1 {
		t.Fatalf("leader change duplicated dispatch: %d posts %v", inbox.posts, err)
	}
}

func TestDispatcherSliceBudget(t *testing.T) {
	for name, tc := range map[string]struct {
		budget *int
		posts  int
		defers int
	}{"default": {nil, 2, 1}, "one": {new(1), 1, 2}, "observe only": {new(0), 0, 3}} {
		t.Run(name, func(t *testing.T) {
			d, in, _, st, inbox := dispatchFixture()
			in.Responsibility.SlicePolicy.Perspectives = []string{"security", "tests", "style"}
			in.Responsibility.QuietPeriod = nil
			in.SliceBudget = tc.budget
			st.now = st.now.Add(time.Hour)
			out, err := d.Run(t.Context(), in)
			if err != nil || inbox.posts != tc.posts || len(out.Queued) != tc.posts || out.Deferred != tc.defers {
				t.Fatalf("posts=%d queued=%v deferred=%d err=%v", inbox.posts, out.Queued, out.Deferred, err)
			}
		})
	}
	d, in, _, _, _ := dispatchFixture()
	for _, bad := range []int{-1, MaxDispatchPerRun + 1} {
		in.SliceBudget = &bad
		if _, err := d.Run(t.Context(), in); err == nil {
			t.Fatalf("budget %d accepted", bad)
		}
	}
}

func TestDiscoveryScheduleIDBindsToTheResponsibility(t *testing.T) {
	if DiscoveryScheduleID("rr-abc") != "review-discovery-rr-abc" {
		t.Fatal(DiscoveryScheduleID("rr-abc"))
	}
}

func TestCheckRulesPaths(t *testing.T) {
	got, err := CheckRulesPaths([]string{"b.md", "a.md", "a.md"})
	if err != nil || !slices.Equal(got, []string{"a.md", "b.md"}) {
		t.Fatalf("%v %v", got, err)
	}
	long := make([]string, MaxRulesPaths+1)
	for i := range long {
		long[i] = fmt.Sprintf("r%d.md", i)
	}
	for name, paths := range map[string][]string{"none": nil, "too many": long, "traversal": {"../x"}, "empty": {""}} {
		if _, err := CheckRulesPaths(paths); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}
