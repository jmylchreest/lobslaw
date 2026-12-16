package readiness

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/github"
	"github.com/jmylchreest/lobslaw/internal/memory"
)

// fakeReader serves canned reads and counts calls; a non-nil error field fails that read.
type fakeReader struct {
	prs       []github.PullRequest
	prCalls   int
	list      github.PullRequests
	reviews   github.Page[github.Review]
	comments  github.Comments
	timeline  github.Timeline
	runs      github.CheckRuns
	status    github.CombinedStatus
	errs      map[string]error
	refs      []string
	listState string
	listHead  string
}

func (f *fakeReader) fail(name string) error { return f.errs[name] }

func (f *fakeReader) PullRequest(context.Context, string, string, int) (github.PullRequest, error) {
	i := min(f.prCalls, len(f.prs)-1)
	f.prCalls++
	if err := f.fail("pr"); err != nil && (f.errs["pr-at"] == nil || f.prCalls == 2) {
		return github.PullRequest{}, err
	}
	return f.prs[i], nil
}

func (f *fakeReader) PullRequestsFromBranch(_ context.Context, _, _, state, branch string) (github.PullRequests, error) {
	f.listState, f.listHead = state, branch
	return f.list, f.fail("list")
}

func (f *fakeReader) PullRequestReviews(context.Context, string, string, int) (github.Page[github.Review], error) {
	return f.reviews, f.fail("reviews")
}

func (f *fakeReader) PullRequestComments(context.Context, string, string, int) (github.Comments, error) {
	return f.comments, f.fail("comments")
}

func (f *fakeReader) PullRequestTimeline(context.Context, string, string, int) (github.Timeline, error) {
	return f.timeline, f.fail("timeline")
}

func (f *fakeReader) CheckRuns(_ context.Context, _, _, ref string) (github.CheckRuns, error) {
	f.refs = append(f.refs, ref)
	return f.runs, f.fail("runs")
}

func (f *fakeReader) CombinedStatus(_ context.Context, _, _, ref string) (github.CombinedStatus, error) {
	f.refs = append(f.refs, ref)
	return f.status, f.fail("status")
}

func pullRequest(head, base, baseRef string, draft *bool) github.PullRequest {
	pr := github.PullRequest{Number: 7, State: "open", User: github.Actor{Login: author}, Draft: draft, RequestedReviewers: []github.Actor{{Login: "hob-bot"}}}
	pr.Head.SHA, pr.Base.SHA, pr.Base.Ref, pr.Base.Repo.DefaultBranch = head, base, baseRef, "main"
	return pr
}

func gapSources(s Snapshot) []Source {
	out := make([]Source, len(s.Gaps))
	for i, g := range s.Gaps {
		out[i] = g.Source
	}
	slices.Sort(out)
	return out
}

func summary(headRef, headRepo, mergedAt string) github.PullRequestSummary {
	var p github.PullRequestSummary
	p.Head.Ref, p.Head.SHA = headRef, baseSHA
	p.Head.Repo = &struct {
		FullName string `json:"full_name"`
	}{headRepo}
	p.MergedAt = mergedAt
	p.Number, p.Base.SHA = 5, headA
	return p
}

func TestCollect(t *testing.T) {
	no := false
	good := func() *fakeReader {
		return &fakeReader{prs: []github.PullRequest{pullRequest(headB, baseSHA, "main", &no)},
			runs:   github.CheckRuns{CheckRuns: []github.CheckRun{{Name: "ci", Status: "completed", Conclusion: "success"}}},
			status: github.CombinedStatus{SHA: headB}}
	}
	cases := []struct {
		name     string
		setup    func(*fakeReader)
		gaps     []Source
		truncMap map[Source]bool
		stale    bool
		base     BaseState
		draft    Tri
		calls    int
	}{
		{name: "complete", setup: func(*fakeReader) {}, draft: TriFalse, calls: 2},
		{name: "draft field absent", setup: func(f *fakeReader) { f.prs[0].Draft = nil }, draft: TriUnknown, calls: 2},
		{name: "head moved at the start", setup: func(f *fakeReader) { f.prs[0].Head.SHA = headA }, stale: true, draft: TriFalse, calls: 1},
		{name: "base moved at the start", setup: func(f *fakeReader) { f.prs[0].Base.SHA = headA }, stale: true, draft: TriFalse, calls: 1},
		{name: "head moved during collection", setup: func(f *fakeReader) {
			f.prs = append(f.prs, pullRequest(headA, baseSHA, "main", &no))
		}, stale: true, draft: TriFalse, calls: 2},
		{name: "base moved during collection", setup: func(f *fakeReader) {
			f.prs = append(f.prs, pullRequest(headB, headA, "main", &no))
		}, stale: true, draft: TriFalse, calls: 2},
		{name: "recheck failed", setup: func(f *fakeReader) { f.errs = map[string]error{"pr": errors.New("boom"), "pr-at": errors.New("2")} },
			gaps: []Source{SourceRecheck}, draft: TriFalse, calls: 2},
		{name: "pull request unreadable", setup: func(f *fakeReader) { f.errs = map[string]error{"pr": errors.New("boom")} }, gaps: []Source{SourcePullRequest}, calls: 1},
		{name: "every other source unreadable", setup: func(f *fakeReader) {
			boom := errors.New("boom")
			f.errs = map[string]error{"reviews": boom, "comments": boom, "timeline": boom, "runs": boom, "status": boom}
		}, gaps: []Source{SourceChecks, SourceComments, SourceReviews, SourceStatuses, SourceTimeline}, draft: TriFalse, calls: 2},
		{name: "truncated sources", setup: func(f *fakeReader) {
			f.reviews.Truncated, f.comments.Truncated, f.timeline.Truncated, f.runs.Truncated, f.status.Truncated = true, true, true, true, true
		}, gaps: []Source{SourceChecks, SourceComments, SourceReviews, SourceStatuses, SourceTimeline},
			truncMap: map[Source]bool{SourceChecks: true, SourceComments: true, SourceReviews: true, SourceStatuses: true, SourceTimeline: true}, draft: TriFalse, calls: 2},
		{name: "status for another sha", setup: func(f *fakeReader) { f.status.SHA = headA }, gaps: []Source{SourceStatuses}, draft: TriFalse, calls: 2},
		{name: "stacked on an open pull request", setup: func(f *fakeReader) {
			f.prs[0].Base.Ref = "feature"
			f.list.PullRequests = []github.PullRequestSummary{summary("feature", "ACME/app", ""), summary("other", "acme/app", "")}
		}, base: BaseState{Found: true, Number: 5, HeadSHA: baseSHA, BaseSHA: headA}, draft: TriFalse, calls: 2},
		{name: "stacked on a merged pull request", setup: func(f *fakeReader) {
			f.prs[0].Base.Ref = "feature"
			f.list.PullRequests = []github.PullRequestSummary{summary("feature", "acme/app", "2026-12-01T00:00:00Z")}
		}, base: BaseState{Found: true, Merged: true, Number: 5, HeadSHA: baseSHA, BaseSHA: headA}, draft: TriFalse, calls: 2},
		{name: "a fork branch with the base name is not the base", setup: func(f *fakeReader) {
			f.prs[0].Base.Ref = "feature"
			f.list.PullRequests = []github.PullRequestSummary{summary("feature", "mallory/app", "2026-12-01T00:00:00Z")}
		}, draft: TriFalse, calls: 2},
		{name: "two candidate bases are unknown", setup: func(f *fakeReader) {
			f.prs[0].Base.Ref = "feature"
			f.list.PullRequests = []github.PullRequestSummary{summary("feature", "acme/app", ""), summary("feature", "acme/app", "")}
		}, gaps: []Source{SourceBase}, draft: TriFalse, calls: 2},
		{name: "truncated listing is unknown", setup: func(f *fakeReader) { f.prs[0].Base.Ref = "feature"; f.list.Truncated = true },
			gaps: []Source{SourceBase}, truncMap: map[Source]bool{SourceBase: true}, draft: TriFalse, calls: 2},
		{name: "a merged same-branch pull request with another head is not the base", setup: func(f *fakeReader) {
			f.prs[0].Base.Ref = "feature"
			p := summary("feature", "acme/app", "2026-12-01T00:00:00Z")
			p.Head.SHA = headA
			f.list.PullRequests = []github.PullRequestSummary{p}
		}, draft: TriFalse, calls: 2},
		{name: "only the candidate at the pinned base counts", setup: func(f *fakeReader) {
			f.prs[0].Base.Ref = "feature"
			old := summary("feature", "acme/app", "2026-12-01T00:00:00Z")
			old.Head.SHA = headA
			f.list.PullRequests = []github.PullRequestSummary{old, summary("feature", "acme/app", "")}
		}, base: BaseState{Found: true, Number: 5, HeadSHA: baseSHA, BaseSHA: headA}, draft: TriFalse, calls: 2},
		{name: "listing error is unknown", setup: func(f *fakeReader) {
			f.prs[0].Base.Ref = "feature"
			f.errs = map[string]error{"list": errors.New("boom")}
		}, gaps: []Source{SourceBase}, draft: TriFalse, calls: 2},
	}
	key := newScenario().snap.Key
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := good()
			tc.setup(f)
			snap, err := Collect(t.Context(), f, key)
			if err != nil {
				t.Fatal(err)
			}
			if got := gapSources(snap); !slices.Equal(got, tc.gaps) && !(len(got) == 0 && len(tc.gaps) == 0) {
				t.Fatalf("gaps %v, want %v", got, tc.gaps)
			}
			for _, g := range snap.Gaps {
				if g.Truncated != tc.truncMap[g.Source] {
					t.Errorf("gap %s truncated=%v", g.Source, g.Truncated)
				}
			}
			if snap.Stale != tc.stale || snap.Draft != tc.draft || snap.Base != tc.base || f.prCalls != tc.calls {
				t.Fatalf("stale=%v draft=%v base=%+v prCalls=%d", snap.Stale, snap.Draft, snap.Base, f.prCalls)
			}
			for _, ref := range f.refs {
				if ref != headB {
					t.Errorf("a read used ref %q, not the pinned head", ref)
				}
			}
		})
	}
}

func TestCollectRecordsPullRequestState(t *testing.T) {
	pr := func(state string) github.PullRequest {
		p := pullRequest(headB, baseSHA, "main", new(false))
		p.State = state
		return p
	}
	for _, tc := range []struct {
		name          string
		first, second string
		open, recheck Tri
	}{
		{"open then open", "open", "open", TriTrue, TriTrue},
		{"closed then closed", "closed", "closed", TriFalse, TriFalse},
		{"open then closed", "open", "closed", TriTrue, TriFalse},
		{"missing then open", "", "open", TriUnknown, TriTrue},
		{"open then missing", "open", "", TriTrue, TriUnknown},
		{"unrecognised state", "merged", "OPEN", TriUnknown, TriUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeReader{prs: []github.PullRequest{pr(tc.first), pr(tc.second)}, status: github.CombinedStatus{SHA: headB}}
			snap, err := Collect(t.Context(), f, newScenario().snap.Key)
			if err != nil || snap.Open != tc.open || snap.RecheckOpen != tc.recheck {
				t.Fatalf("open=%v recheck=%v err=%v", snap.Open, snap.RecheckOpen, err)
			}
		})
	}
}

func TestCollectFiltersTheStackLookupByBaseBranch(t *testing.T) {
	f := &fakeReader{prs: []github.PullRequest{pullRequest(headB, baseSHA, "feature", new(false))}, status: github.CombinedStatus{SHA: headB}}
	if _, err := Collect(t.Context(), f, newScenario().snap.Key); err != nil || f.listState != "all" || f.listHead != "feature" {
		t.Fatalf("state %q head %q err %v", f.listState, f.listHead, err)
	}
}

func TestCollectFeedsEvaluate(t *testing.T) {
	f := &fakeReader{prs: []github.PullRequest{pullRequest(headB, baseSHA, "main", new(false))}, status: github.CombinedStatus{SHA: headB},
		timeline: github.Timeline{Truncated: true}}
	s := newScenario()
	snap, err := Collect(t.Context(), f, s.snap.Key)
	if err != nil {
		t.Fatal(err)
	}
	got := Evaluate(s.policy, snap, s.obs, nil, s.planned, s.now)
	if !got.Eligible || len(got.Holds) != 0 {
		t.Fatalf("a timeline gap before any review should not matter: %+v", got)
	}
	s.receipt(headB, -3*time.Hour)
	if got := Evaluate(s.policy, snap, s.obs, s.receipts, s.planned, s.now); got.Eligible || !slices.Contains(got.Holds, HoldTruncated) {
		t.Fatalf("a timeline gap after a review must hold: %+v", got)
	}
}

func TestCollectRejectsBadKeysAndCancellation(t *testing.T) {
	f := &fakeReader{prs: []github.PullRequest{pullRequest(headB, baseSHA, "main", new(false))}}
	key := newScenario().snap.Key
	for _, mutate := range []func(*memory.ReviewKey){
		func(k *memory.ReviewKey) { k.Repository = "norepo" },
		func(k *memory.ReviewKey) { k.PRNumber = 0 },
		func(k *memory.ReviewKey) { k.PRNumber = 1 << 40 },
	} {
		k := key
		mutate(&k)
		if _, err := Collect(t.Context(), f, k); err == nil {
			t.Errorf("key %+v accepted", k)
		}
	}
	if f.prCalls != 0 {
		t.Fatal("a bad key reached GitHub")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Collect(ctx, f, key); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled context: %v", err)
	}
}
