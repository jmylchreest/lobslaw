package github

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestReviewerReads(t *testing.T) {
	for _, tc := range []struct {
		name, path, body string
		call             func(*testing.T, context.Context, *Service) error
	}{
		{"checks", "/repos/alice/repo/commits/feature%2Fa/check-runs", `{"total_count":101,"check_runs":[{"id":4,"name":"tests","conclusion":"success"}]}`, func(t *testing.T, ctx context.Context, s *Service) error {
			v, e := s.CheckRuns(ctx, "alice", "repo", "feature/a")
			if e == nil && (!v.Truncated || len(v.CheckRuns) != 1) {
				t.Error("check bounds")
			}
			return e
		}},
		{"status", "/repos/alice/repo/commits/feature%2Fa/status", `{"state":"success","total_count":101,"statuses":[{"id":5,"context":"ci"}]}`, func(t *testing.T, ctx context.Context, s *Service) error {
			v, e := s.CombinedStatus(ctx, "alice", "repo", "feature/a")
			if e == nil && (!v.Truncated || v.State != "success") {
				t.Error("status bounds")
			}
			return e
		}},
		{"commits", "/repos/alice/repo/pulls/7/commits", `[{"sha":"abc","commit":{"message":"change"}}]`, func(t *testing.T, ctx context.Context, s *Service) error {
			v, e := s.PullRequestCommits(ctx, "alice", "repo", 7)
			if e == nil && (len(v.Items) != 1 || !v.Truncated) {
				t.Error("commit bounds")
			}
			return e
		}},
		{"reviews", "/repos/alice/repo/pulls/7/reviews", `[{"id":5,"state":"APPROVED","body":"review"}]`, func(t *testing.T, ctx context.Context, s *Service) error {
			v, e := s.PullRequestReviews(ctx, "alice", "repo", 7)
			if e == nil && (len(v.Items) != 1 || !v.Truncated) {
				t.Error("review bounds")
			}
			return e
		}},
		{"compare", "/repos/alice/repo/compare/main...feature%2Fa", `{"total_commits":101,"ahead_by":101,"commits":[{"sha":"abc"}],"files":[{"filename":"a.go"}]}`, func(t *testing.T, ctx context.Context, s *Service) error {
			v, e := s.Compare(ctx, "alice", "repo", "main", "feature/a")
			if e == nil && (!v.Truncated || len(v.Files) != 1) {
				t.Error("compare bounds")
			}
			return e
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := readFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.EscapedPath() != tc.path || r.URL.Query().Get("per_page") != "100" {
					t.Errorf("request %s", r.URL)
				}
				w.Header().Set("Link", `<https://evil.example>; rel="next"`)
				writeJSON(w, tc.body)
			})
			if err := tc.call(t, aliceContext(t), s); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPullRequestComments(t *testing.T) {
	s, _ := readFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/alice/repo/issues/7/comments":
			writeJSON(w, `[{"id":1,"body":"discussion"}]`)
		case "/repos/alice/repo/pulls/7/comments":
			w.Header().Set("Link", `<https://evil.example>; rel="next"`)
			writeJSON(w, `[{"id":2,"body":"inline","path":"a.go","line":3}]`)
		default:
			t.Errorf("request %s", r.URL)
		}
	})
	v, err := s.PullRequestComments(aliceContext(t), "alice", "repo", 7)
	if err != nil || len(v.Discussion) != 1 || len(v.Inline) != 1 || !v.Truncated {
		t.Fatalf("comments %+v %v", v, err)
	}
}

func TestReviewerReadValidationAndBounds(t *testing.T) {
	t.Run("invalid refs never reach GitHub", func(t *testing.T) {
		s, _ := readFixture(t, func(http.ResponseWriter, *http.Request) { t.Error("invalid ref reached provider") })
		for _, ref := range []string{"", "..", "../other", "branch/../../other", "a\nb", strings.Repeat("x", maxRefBytes+1)} {
			if _, err := s.CheckRuns(aliceContext(t), "alice", "repo", ref); err == nil {
				t.Errorf("check ref %q accepted", ref)
			}
			if _, err := s.CombinedStatus(aliceContext(t), "alice", "repo", ref); err == nil {
				t.Errorf("status ref %q accepted", ref)
			}
			if _, err := s.Compare(aliceContext(t), "alice", "repo", ref, "main"); err == nil {
				t.Errorf("compare base %q accepted", ref)
			}
			if _, err := s.Compare(aliceContext(t), "alice", "repo", "main", ref); err == nil {
				t.Errorf("compare head %q accepted", ref)
			}
		}
	})
	t.Run("oversized lists refused", func(t *testing.T) {
		items := make([]string, MaxReviewItems+1)
		for i := range items {
			items[i] = `{}`
		}
		array := "[" + strings.Join(items, ",") + "]"
		s, _ := readFixture(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "check-runs"):
				writeJSON(w, `{"check_runs":`+array+`}`)
			case strings.HasSuffix(r.URL.Path, "status"):
				writeJSON(w, `{"statuses":`+array+`}`)
			case strings.Contains(r.URL.Path, "/compare/"):
				writeJSON(w, `{"commits":`+array+`}`)
			default:
				writeJSON(w, array)
			}
		})
		ctx := aliceContext(t)
		if _, err := s.CheckRuns(ctx, "alice", "repo", "main"); err == nil {
			t.Error("check list unbounded")
		}
		if _, err := s.CombinedStatus(ctx, "alice", "repo", "main"); err == nil {
			t.Error("status list unbounded")
		}
		if _, err := s.PullRequestCommits(ctx, "alice", "repo", 7); err == nil {
			t.Error("commit list unbounded")
		}
		if _, err := s.PullRequestReviews(ctx, "alice", "repo", 7); err == nil {
			t.Error("review list unbounded")
		}
		if _, err := s.PullRequestComments(ctx, "alice", "repo", 7); err == nil {
			t.Error("comment list unbounded")
		}
		if _, err := s.Compare(ctx, "alice", "repo", "main", "branch"); err == nil {
			t.Error("comparison unbounded")
		}
	})
	t.Run("comparison files explicitly truncated", func(t *testing.T) {
		files := make([]string, MaxChangedFiles+1)
		for i := range files {
			files[i] = `{"filename":"a.go"}`
		}
		s, _ := readFixture(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, `{"files":[`+strings.Join(files, ",")+`],"commits":[]}`)
		})
		out, err := s.Compare(aliceContext(t), "alice", "repo", "main", "branch")
		if err != nil || len(out.Files) != MaxChangedFiles || !out.Truncated {
			t.Fatalf("compare %+v %v", out, err)
		}
	})
}
