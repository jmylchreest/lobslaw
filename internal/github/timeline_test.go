package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const timelineBody = `[
 {"event":"review_requested","actor":{"login":"author"},"review_requester":{"login":"requester"},"created_at":"2026-12-15T10:00:00+01:00","requested_reviewer":{"login":"Reviewer"}},
 {"event":"review_requested","actor":{"login":"author"},"created_at":"2026-12-15T11:00:00Z","requested_team":{"slug":"core","name":"Core"}},
 {"event":"review_request_removed","actor":{"login":"author"},"created_at":"2026-12-15T12:00:00Z","requested_reviewer":{"login":"Reviewer"}},
 {"event":"ready_for_review","actor":{"login":"author"},"created_at":null},
 {"event":"convert_to_draft","actor":{"login":"author"}},
 {"event":"head_ref_force_pushed","actor":{"login":"author"},"created_at":"not a time","commit_id":"` + sha40a + `"},
 {"event":"committed","sha":"` + sha40b + `","author":{"date":"2026-12-01T00:00:00Z"},"committer":{"date":"2026-12-15T13:00:00Z"}},
 {"event":"committed","sha":"short","committer":{"date":null}},
 {"event":"labeled","actor":{"login":"author"},"created_at":"2026-12-15T14:00:00Z"},
 {"event":"commented","created_at":"2026-12-15T15:00:00Z"},
 null
]`

const (
	sha40a = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	sha40b = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func TestPullRequestTimeline(t *testing.T) {
	s, _ := readFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/alice/repo/issues/7/timeline" || r.URL.Query().Get("per_page") != "100" || r.URL.Query().Get("page") != "" {
			t.Errorf("unexpected request %s", r.URL)
		}
		w.Header().Set("Link", `<https://evil.example/timeline?page=2>; rel="next"`)
		writeJSON(w, timelineBody)
	})
	got, err := s.PullRequestTimeline(aliceContext(t), "alice", "repo", 7)
	if err != nil {
		t.Fatal(err)
	}
	want := []TimelineEvent{
		{Event: "review_requested", Actor: "author", ReviewRequester: "requester", RequestedReviewer: "Reviewer", CreatedAt: "2026-12-15T09:00:00Z"},
		{Event: "review_requested", Actor: "author", RequestedTeam: "core", CreatedAt: "2026-12-15T11:00:00Z"},
		{Event: "review_request_removed", Actor: "author", RequestedReviewer: "Reviewer", CreatedAt: "2026-12-15T12:00:00Z"},
		{Event: "ready_for_review", Actor: "author"},
		{Event: "convert_to_draft", Actor: "author"},
		{Event: "head_ref_force_pushed", Actor: "author", SHA: sha40a},
		{Event: "committed", SHA: sha40b, CreatedAt: "2026-12-15T13:00:00Z"},
		{Event: "committed"},
	}
	if len(got.Events) != len(want) {
		t.Fatalf("events %+v", got.Events)
	}
	for i := range want {
		if got.Events[i] != want[i] {
			t.Errorf("event %d = %+v, want %+v", i, got.Events[i], want[i])
		}
	}
	if got.Omitted != 3 || !got.Truncated {
		t.Fatalf("omitted=%d truncated=%v", got.Omitted, got.Truncated)
	}
}

func TestPullRequestTimelineNeverFillsUnknownTimes(t *testing.T) {
	before := time.Now().UTC().Format("2006-01-02")
	s, _ := readFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, `[{"event":"ready_for_review"},{"event":"committed","committer":{}}]`)
	})
	got, err := s.PullRequestTimeline(aliceContext(t), "alice", "repo", 7)
	if err != nil || got.Truncated {
		t.Fatalf("%+v %v", got, err)
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), "created_at") || strings.Contains(string(raw), before) {
		t.Fatalf("an unknown time was filled: %s", raw)
	}
}

func TestPullRequestTimelineBounds(t *testing.T) {
	items := strings.Repeat(`{"event":"labeled"},`, MaxReviewItems) + `{"event":"labeled"}`
	for name, tc := range map[string]struct{ body, wantErr string }{
		"over page":     {"[" + items + "]", "exceeded limit"},
		"invalid json":  {`{"event":`, "invalid provider response"},
		"object":        {`{"event":"committed"}`, "invalid provider response"},
		"oversize body": {"[" + strings.Repeat(" ", responseLimit+1) + "]", "exceeded limit"},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := readFixture(t, func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, tc.body) })
			_, err := s.PullRequestTimeline(aliceContext(t), "alice", "repo", 7)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v", err)
			}
		})
	}
	t.Run("full page is not truncated without a next link", func(t *testing.T) {
		s, _ := readFixture(t, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, "["+strings.TrimSuffix(strings.Repeat(`{"event":"labeled"},`, MaxReviewItems), ",")+"]")
		})
		got, err := s.PullRequestTimeline(aliceContext(t), "alice", "repo", 7)
		if err != nil || got.Truncated || got.Omitted != MaxReviewItems || len(got.Events) != 0 {
			t.Fatalf("%+v %v", got, err)
		}
	})
}

func TestPullRequestTimelineArguments(t *testing.T) {
	s, _ := readFixture(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("invalid arguments reached GitHub: %s", r.URL)
	})
	ctx := aliceContext(t)
	for _, number := range []int{0, -1} {
		if _, err := s.PullRequestTimeline(ctx, "alice", "repo", number); err == nil {
			t.Fatalf("number %d accepted", number)
		}
	}
	for _, owner := range []string{"", "a/b", "../x"} {
		if _, err := s.PullRequestTimeline(ctx, owner, "repo", 7); err == nil {
			t.Fatalf("owner %q accepted", owner)
		}
	}
}

func TestPullRequestTimelineScopeRefusedBeforeToken(t *testing.T) {
	calls := 0
	svc, ctx, vault := fixture(t, func(http.ResponseWriter, *http.Request) { calls++ })
	seed(ctx, t, vault, time.Now().Add(-time.Hour))
	if _, err := svc.PullRequestTimeline(ctx, "bob", "public", 7); err == nil || err.Error() != "github: repository is outside this node's GitHub scope" {
		t.Fatalf("scope refusal: %v", err)
	}
	svc.cfg.RepositoryAccess = func(_ context.Context, repo string) error {
		return errors.New("policy refused " + repo)
	}
	if _, err := svc.PullRequestTimeline(ctx, "alice", "repo", 7); err == nil || !strings.Contains(err.Error(), "policy refused alice/repo") {
		t.Fatalf("policy narrowing: %v", err)
	}
	if calls != 0 {
		t.Fatalf("a refused read contacted GitHub %d times", calls)
	}
}

// timelinePages serves numbered pages of labelled events and records every request.
type timelinePages struct {
	mu       sync.Mutex
	sizes    map[int]int
	link     func(page int) string
	requests []string
	hosts    []string
}

func (p *timelinePages) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		page := 1
		if raw := r.URL.Query().Get("page"); raw != "" {
			page, _ = strconv.Atoi(raw)
		}
		p.mu.Lock()
		p.requests = append(p.requests, r.URL.RequestURI())
		p.hosts = append(p.hosts, r.Host)
		p.mu.Unlock()
		if p.link != nil {
			w.Header().Set("Link", p.link(page))
		}
		events := make([]string, p.sizes[page])
		for i := range events {
			events[i] = fmt.Sprintf(`{"event":"review_requested","created_at":"2026-12-15T10:00:00Z","requested_reviewer":{"login":"p%d-e%d"}}`, page, i)
		}
		writeJSON(w, "["+strings.Join(events, ",")+"]")
	}
}

func (p *timelinePages) assertRequests(t *testing.T, want ...string) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.requests) > maxTimelineRequests {
		t.Fatalf("%d requests exceed the bound of %d", len(p.requests), maxTimelineRequests)
	}
	if !slices.Equal(p.requests, want) {
		t.Fatalf("requests %v, want %v", p.requests, want)
	}
	for _, host := range p.hosts {
		if host != "api.github.com" {
			t.Fatalf("request went to %q, not the configured API origin", host)
		}
	}
}

func hostileLink(last string) func(int) string {
	return func(int) string {
		return `<https://evil.example/repos/x/y/issues/7/timeline?page=2>; rel="next", <https://evil.example/other?per_page=100&page=` + last + `>; rel="last"`
	}
}

const (
	timelinePath = "/repos/alice/repo/issues/7/timeline?per_page=100"
	pagedPath    = timelinePath + "&page="
)

func reviewers(tl Timeline) []string {
	out := make([]string, len(tl.Events))
	for i, e := range tl.Events {
		out[i] = e.RequestedReviewer
	}
	return out
}

func TestPullRequestTimelineReturnsNewestWindow(t *testing.T) {
	pages := &timelinePages{sizes: map[int]int{1: 100, 2: 100, 3: 5}, link: hostileLink("3")}
	s, _ := readFixture(t, pages.handler(t))
	got, err := s.PullRequestTimeline(aliceContext(t), "alice", "repo", 7)
	if err != nil {
		t.Fatal(err)
	}
	pages.assertRequests(t, timelinePath, pagedPath+"3", pagedPath+"2")
	names := reviewers(got)
	if len(names) != MaxReviewItems || names[0] != "p2-e5" || names[94] != "p2-e99" || names[95] != "p3-e0" || names[99] != "p3-e4" {
		t.Fatalf("window %v", names)
	}
	if !got.Truncated || !got.OldestOmitted {
		t.Fatalf("truncated=%v oldest_omitted=%v", got.Truncated, got.OldestOmitted)
	}
}

func TestPullRequestTimelineFullLastPageNeedsNoPreviousPage(t *testing.T) {
	pages := &timelinePages{sizes: map[int]int{1: 100, 2: 100, 3: 100}, link: hostileLink("3")}
	s, _ := readFixture(t, pages.handler(t))
	got, err := s.PullRequestTimeline(aliceContext(t), "alice", "repo", 7)
	if err != nil {
		t.Fatal(err)
	}
	pages.assertRequests(t, timelinePath, pagedPath+"3")
	if names := reviewers(got); len(names) != MaxReviewItems || names[0] != "p3-e0" || !got.OldestOmitted {
		t.Fatalf("window %v %+v", names, got)
	}
}

func TestPullRequestTimelineTwoPagesReusesFirst(t *testing.T) {
	pages := &timelinePages{sizes: map[int]int{1: 100, 2: 3}, link: hostileLink("2")}
	s, _ := readFixture(t, pages.handler(t))
	got, err := s.PullRequestTimeline(aliceContext(t), "alice", "repo", 7)
	if err != nil {
		t.Fatal(err)
	}
	pages.assertRequests(t, timelinePath, pagedPath+"2")
	if names := reviewers(got); len(names) != MaxReviewItems || names[0] != "p1-e3" || names[97] != "p2-e0" || !got.Truncated || !got.OldestOmitted {
		t.Fatalf("window %v %+v", names, got)
	}
}

func TestPullRequestTimelineShortTwoPagesKeepsEverything(t *testing.T) {
	pages := &timelinePages{sizes: map[int]int{1: 40, 2: 3}, link: hostileLink("2")}
	s, _ := readFixture(t, pages.handler(t))
	got, err := s.PullRequestTimeline(aliceContext(t), "alice", "repo", 7)
	if err != nil {
		t.Fatal(err)
	}
	pages.assertRequests(t, timelinePath, pagedPath+"2")
	if len(got.Events) != 43 || got.Truncated || got.OldestOmitted {
		t.Fatalf("%d events %+v", len(got.Events), got)
	}
}

func TestPullRequestTimelineUnusableLastPageIsTruncated(t *testing.T) {
	for _, last := range []string{"abc", "0", "-3", "", "1001", "99999999999999999999", "2x"} {
		t.Run("page="+last, func(t *testing.T) {
			pages := &timelinePages{sizes: map[int]int{1: 100}, link: hostileLink(last)}
			s, _ := readFixture(t, pages.handler(t))
			got, err := s.PullRequestTimeline(aliceContext(t), "alice", "repo", 7)
			if err != nil {
				t.Fatal(err)
			}
			pages.assertRequests(t, timelinePath)
			if !got.Truncated || got.OldestOmitted || len(got.Events) != MaxReviewItems {
				t.Fatalf("%+v", got)
			}
		})
	}
	t.Run("unparseable target", func(t *testing.T) {
		pages := &timelinePages{sizes: map[int]int{1: 2}, link: func(int) string { return `<http://[::1>; rel="last"` }}
		s, _ := readFixture(t, pages.handler(t))
		got, err := s.PullRequestTimeline(aliceContext(t), "alice", "repo", 7)
		if err != nil || !got.Truncated {
			t.Fatalf("%+v %v", got, err)
		}
		pages.assertRequests(t, timelinePath)
	})
}

func TestPullRequestTimelineLastPageBounds(t *testing.T) {
	pages := &timelinePages{sizes: map[int]int{1: 100, maxTimelinePage: 1, maxTimelinePage - 1: 100}, link: hostileLink(strconv.Itoa(maxTimelinePage))}
	s, _ := readFixture(t, pages.handler(t))
	got, err := s.PullRequestTimeline(aliceContext(t), "alice", "repo", 7)
	if err != nil {
		t.Fatal(err)
	}
	pages.assertRequests(t, timelinePath, pagedPath+strconv.Itoa(maxTimelinePage), pagedPath+strconv.Itoa(maxTimelinePage-1))
	if !got.OldestOmitted || len(got.Events) != MaxReviewItems {
		t.Fatalf("%+v", got)
	}
}

func TestPullRequestTimelineSingleLastPageIsComplete(t *testing.T) {
	pages := &timelinePages{sizes: map[int]int{1: 2}, link: func(int) string { return `<https://evil.example/x?page=1>; rel="last"` }}
	s, _ := readFixture(t, pages.handler(t))
	got, err := s.PullRequestTimeline(aliceContext(t), "alice", "repo", 7)
	if err != nil || got.Truncated || got.OldestOmitted || len(got.Events) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	pages.assertRequests(t, timelinePath)
}

func TestPullRequestTimelineLaterPageErrorFailsClosed(t *testing.T) {
	s, _ := readFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "" {
			w.Header().Set("Link", `<x?page=3>; rel="last"`)
			writeJSON(w, `[]`)
			return
		}
		http.Error(w, "boom", http.StatusInternalServerError)
	})
	if _, err := s.PullRequestTimeline(aliceContext(t), "alice", "repo", 7); err == nil {
		t.Fatal("a failed page produced a result")
	}
}

func TestPullRequestTimelineReviewRequester(t *testing.T) {
	long := strings.Repeat("a", maxLoginBytes+1)
	s, _ := readFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, `[
 {"event":"review_requested","actor":{"login":"actor"},"review_requester":{"login":"requester"},"created_at":"2026-12-15T10:00:00Z","requested_reviewer":{"login":"r"}},
 {"event":"review_request_removed","actor":{"login":"actor"},"review_requester":{"login":"bad\nlogin"},"created_at":"2026-12-15T10:00:00Z"},
 {"event":"review_requested","review_requester":{"login":"`+long+`"},"created_at":"2026-12-15T10:00:00Z"},
 {"event":"review_requested","review_requester":null,"created_at":"2026-12-15T10:00:00Z"}
]`)
	})
	got, err := s.PullRequestTimeline(aliceContext(t), "alice", "repo", 7)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"requester", "", "", ""}
	for i, e := range got.Events {
		if e.ReviewRequester != want[i] {
			t.Errorf("event %d requester %q, want %q", i, e.ReviewRequester, want[i])
		}
	}
	if got.Events[0].Actor != "actor" || len(got.Events) != 4 {
		t.Fatalf("%+v", got.Events)
	}
}
