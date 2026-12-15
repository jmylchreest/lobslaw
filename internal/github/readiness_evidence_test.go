package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// Exercise the HTTP decoder and returned JSON: upstream facts must not disappear
// between GitHub and the reviewer, nor require a second credential path to recover.
func TestReadinessEvidencePreserved(t *testing.T) {
	for _, tc := range []struct {
		name, path, body string
		call             func(context.Context, *Service) (any, error)
		want             []string
	}{
		{"pr", "/repos/alice/repo/pulls/7", `{"number":7,"user":{"login":"author"},"draft":true,"requested_reviewers":[{"login":"reviewer"}],"created_at":"2026-12-01T01:00:00Z","updated_at":"2026-12-15T01:00:00Z","base":{"sha":"base-sha","ref":"stack-base","repo":{"full_name":"alice/repo","default_branch":"main"}},"head":{"sha":"head-sha"},"changed_files":0}`,
			func(ctx context.Context, s *Service) (any, error) { return s.PullRequest(ctx, "alice", "repo", 7) },
			[]string{`"user":{"login":"author"}`, `"draft":true`, `"requested_reviewers":[{"login":"reviewer"}]`, `"created_at":"2026-12-01T01:00:00Z"`, `"updated_at":"2026-12-15T01:00:00Z"`, `"full_name":"alice/repo"`, `"default_branch":"main"`, `"sha":"base-sha"`, `"sha":"head-sha"`}},
		{"reviews", "/repos/alice/repo/pulls/7/reviews", `[{"id":5,"user":{"login":"reviewer"},"commit_id":"old-head","submitted_at":"2026-12-14T01:00:00Z"}]`,
			func(ctx context.Context, s *Service) (any, error) {
				return s.PullRequestReviews(ctx, "alice", "repo", 7)
			},
			[]string{`"submitted_at":"2026-12-14T01:00:00Z"`, `"commit_id":"old-head"`}},
		{"comments", "/repos/alice/repo/issues/7/comments", `[{"id":1,"user":{"login":"author"},"body":"ready for review","created_at":"2026-12-15T02:00:00Z","updated_at":"2026-12-15T03:00:00Z"}]`,
			func(ctx context.Context, s *Service) (any, error) {
				return s.PullRequestComments(ctx, "alice", "repo", 7)
			},
			[]string{`"created_at":"2026-12-15T02:00:00Z"`, `"updated_at":"2026-12-15T03:00:00Z"`, `"login":"author"`}},
		{"inline comments", "/repos/alice/repo/pulls/7/comments", `[{"id":2,"created_at":"2026-12-15T02:00:00Z","updated_at":"2026-12-15T03:00:00Z"}]`,
			func(ctx context.Context, s *Service) (any, error) {
				return s.PullRequestComments(ctx, "alice", "repo", 7)
			},
			[]string{`"created_at":"2026-12-15T02:00:00Z"`, `"updated_at":"2026-12-15T03:00:00Z"`}},
		{"checks", "/repos/alice/repo/commits/head-sha/check-runs", `{"total_count":1,"check_runs":[{"id":3,"started_at":"2026-12-15T04:00:00Z","completed_at":"2026-12-15T05:00:00Z","status":"completed","conclusion":"cancelled"}]}`,
			func(ctx context.Context, s *Service) (any, error) {
				return s.CheckRuns(ctx, "alice", "repo", "head-sha")
			},
			[]string{`"started_at":"2026-12-15T04:00:00Z"`, `"completed_at":"2026-12-15T05:00:00Z"`, `"conclusion":"cancelled"`}},
		{"statuses", "/repos/alice/repo/commits/head-sha/status", `{"state":"success","total_count":1,"statuses":[{"id":4,"created_at":"2026-12-15T06:00:00Z","updated_at":"2026-12-15T07:00:00Z"}]}`,
			func(ctx context.Context, s *Service) (any, error) {
				return s.CombinedStatus(ctx, "alice", "repo", "head-sha")
			},
			[]string{`"created_at":"2026-12-15T06:00:00Z"`, `"updated_at":"2026-12-15T07:00:00Z"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := readFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == tc.path {
					writeJSON(w, tc.body)
					return
				}
				switch r.URL.Path {
				case "/repos/alice/repo/pulls/7/files", "/repos/alice/repo/issues/7/comments", "/repos/alice/repo/pulls/7/comments":
					writeJSON(w, `[]`)
				default:
					t.Errorf("unexpected endpoint %s", r.URL.Path)
					http.NotFound(w, r)
				}
			})
			result, err := tc.call(aliceContext(t), s)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.want {
				if !strings.Contains(string(raw), want) {
					t.Errorf("missing readiness fact %s in %s", want, raw)
				}
			}
		})
	}
}

func TestPullRequestRequestedReviewerBounds(t *testing.T) {
	calls := 0
	s, _ := readFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/repos/alice/repo/pulls/7" {
			t.Errorf("oversized metadata reached file endpoint %s", r.URL.Path)
		}
		writeJSON(w, `{"requested_reviewers":[`+strings.TrimSuffix(strings.Repeat(`{"login":"reviewer"},`, MaxReviewItems+1), ",")+`]}`)
	})
	if _, err := s.PullRequest(aliceContext(t), "alice", "repo", 7); err == nil || calls != 1 {
		t.Fatalf("unbounded reviewers: %v calls=%d", err, calls)
	}
}

func TestMissingReadinessTimestampsRemainUnknown(t *testing.T) {
	for _, v := range []any{Review{}, Comment{}, CheckRun{}, CommitStatus{}} {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"submitted_at", "created_at", "updated_at", "started_at", "completed_at"} {
			if strings.Contains(string(raw), fmt.Sprintf(`"%s":`, name)) {
				t.Fatalf("absent timestamp fabricated in %s", raw)
			}
		}
	}
}

func TestPullRequestDraftEvidence(t *testing.T) {
	for _, endpoint := range []string{"metadata", "listing"} {
		t.Run(endpoint, func(t *testing.T) {
			for _, tc := range []struct {
				name, field  string
				known, draft bool
			}{
				{name: "absent"},
				{name: "null", field: `,"draft":null`},
				{name: "false", field: `,"draft":false`, known: true},
				{name: "true", field: `,"draft":true`, known: true, draft: true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					calls := 0
					svc, _ := readFixture(t, func(w http.ResponseWriter, r *http.Request) {
						calls++
						body := `{"number":7,"changed_files":0` + tc.field + `}`
						switch {
						case endpoint == "listing" && r.URL.Path == "/repos/alice/repo/pulls":
							writeJSON(w, "["+body+"]")
						case endpoint == "metadata" && r.URL.Path == "/repos/alice/repo/pulls/7":
							writeJSON(w, body)
						case endpoint == "metadata" && r.URL.Path == "/repos/alice/repo/pulls/7/files":
							writeJSON(w, `[]`)
						default:
							t.Errorf("unexpected request %s", r.URL.Path)
							http.NotFound(w, r)
						}
					})
					var result any
					wantCalls := 2
					if endpoint == "listing" {
						out, err := svc.PullRequests(aliceContext(t), "alice", "repo", "")
						if err != nil {
							t.Fatal(err)
						}
						if len(out.PullRequests) != 1 {
							t.Fatalf("listing returned %d PRs", len(out.PullRequests))
						}
						result = out.PullRequests[0]
						wantCalls = 1
					} else {
						out, err := svc.PullRequest(aliceContext(t), "alice", "repo", 7)
						if err != nil {
							t.Fatal(err)
						}
						result = out
					}
					raw, err := json.Marshal(result)
					if err != nil {
						t.Fatal(err)
					}
					var fields map[string]any
					if err := json.Unmarshal(raw, &fields); err != nil {
						t.Fatal(err)
					}
					got, present := fields["draft"]
					if present != tc.known || (present && got != tc.draft) {
						t.Fatalf("draft evidence: got value=%v present=%v; want value=%v present=%v", got, present, tc.draft, tc.known)
					}
					if calls != wantCalls {
						t.Fatalf("request count=%d; want %d", calls, wantCalls)
					}
				})
			}
		})
	}
}
