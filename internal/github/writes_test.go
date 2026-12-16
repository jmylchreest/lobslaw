package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func writeFixture(t *testing.T, handler http.HandlerFunc) (*Service, context.Context, *testCredentials, *[]types.AuditEntry) {
	t.Helper()
	s, ctx, v := fixture(t, handler)
	seed(ctx, t, v, time.Now().Add(time.Hour))
	_, key, _ := credentialContext(ctx)
	p, err := v.Get(ctx, "github", key)
	if err != nil {
		t.Fatal(err)
	}
	p.ConnectorData = []byte(`{"connected":true,"login":"alice","write_access":true}`)
	if err := v.Put(ctx, p); err != nil {
		t.Fatal(err)
	}
	entries := []types.AuditEntry{}
	s.cfg.Audit = func(_ context.Context, e types.AuditEntry) error { entries = append(entries, e); return nil }
	return s, ctx, v, &entries
}

func TestGitHubWrites(t *testing.T) {
	for _, action := range []string{"comment", "review", "merge"} {
		t.Run(action, func(t *testing.T) {
			calls := 0
			s, ctx, _, entries := writeFixture(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Header.Get("Authorization") != "Bearer access-secret" {
					t.Error("connection token missing")
				}
				if r.Method == http.MethodGet {
					writeJSON(w, `{"head":{"sha":"`+strings.Repeat("a", 40)+`"}}`)
					return
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				switch action {
				case "comment":
					if r.URL.Path != "/repos/alice/repo/issues/7/comments" || body["body"] != "hello" {
						t.Error("comment request")
					}
				case "review":
					comments, ok := body["comments"].([]any)
					if r.URL.Path != "/repos/alice/repo/pulls/7/reviews" || body["event"] != "APPROVE" || !ok || len(comments) != 1 {
						t.Error("review request")
					}
				case "merge":
					if r.Method != http.MethodPut || body["sha"] != strings.Repeat("a", 40) || body["merge_method"] != "squash" {
						t.Error("unsafe merge")
					}
				}
				if action == "merge" {
					writeJSON(w, `{"merged":true,"sha":"merged-sha"}`)
				} else {
					w.WriteHeader(http.StatusCreated)
					writeJSON(w, `{"id":123,"user":{"login":"alice"}}`)
				}
			})
			var err error
			switch action {
			case "comment":
				_, err = s.Comment(ctx, "alice", "repo", 7, "hello")
			case "review":
				_, err = s.Review(ctx, "alice", "repo", 7, ReviewInput{Event: "APPROVE", Body: "review", CommitID: strings.Repeat("a", 40), Comments: []InlineComment{{Path: "a.go", Line: 3, Side: "RIGHT", Body: "inline"}}})
			case "merge":
				_, err = s.Merge(ctx, "alice", "repo", 7, strings.Repeat("a", 40), "Checks and review passed")
			}
			if err != nil {
				t.Fatal(err)
			}
			if calls == 0 || len(*entries) != 2 {
				t.Fatalf("calls=%d audit=%+v", calls, *entries)
			}
			last := (*entries)[1]
			if last.ActorScope != "user:alice" || last.Action != "github:"+action || last.Target != "alice/repo#7" || last.ResultHash == "" {
				t.Fatalf("audit %+v", last)
			}
		})
	}
}

func TestStaleHeadNeverMerges(t *testing.T) {
	s, ctx, _, _ := writeFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("stale head sent write")
		}
		writeJSON(w, `{"head":{"sha":"`+strings.Repeat("b", 40)+`"}}`)
	})
	if _, err := s.Merge(ctx, "alice", "repo", 7, strings.Repeat("a", 40), "approved"); err == nil || !strings.Contains(err.Error(), "head") {
		t.Fatalf("stale: %v", err)
	}
}

func TestLegacyConnectionAndWriteScope(t *testing.T) {
	s, ctx, v, _ := writeFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("denied write reached API")
		}
		writeJSON(w, `[]`)
	})
	seed(ctx, t, v, time.Now().Add(time.Hour))
	if _, err := s.PullRequests(ctx, "alice", "repo", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Comment(ctx, "alice", "repo", 7, "hello"); err == nil || !strings.Contains(err.Error(), "reconnect") {
		t.Fatalf("legacy %v", err)
	}
	if _, err := s.Comment(ctx, "other", "repo", 7, "hello"); err == nil || !strings.Contains(err.Error(), "scope") {
		t.Fatalf("scope %v", err)
	}
}

func TestMergeHeadChangeAtDispatch(t *testing.T) {
	calls := 0
	s, ctx, _, entries := writeFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method == http.MethodGet {
			writeJSON(w, `{"head":{"sha":"`+strings.Repeat("a", 40)+`"}}`)
			return
		}
		var input struct {
			SHA    string `json:"sha"`
			Method string `json:"merge_method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			return
		}
		if input.SHA != strings.Repeat("a", 40) || input.Method != "squash" {
			t.Error("missing atomic merge guard")
		}
		w.WriteHeader(http.StatusConflict)
	})
	if _, err := s.Merge(ctx, "alice", "repo", 7, strings.Repeat("a", 40), "Review passed"); err == nil || !strings.Contains(err.Error(), "nothing merged") {
		t.Fatalf("race %v", err)
	}
	if calls != 2 || len(*entries) != 2 || (*entries)[1].Effect != types.EffectDeny {
		t.Fatalf("calls=%d audit=%+v", calls, *entries)
	}
	if got := (*entries)[0].Argv; len(got) != 2 || got[0] != strings.Repeat("a", 40) || got[1] != "Review passed" {
		t.Fatalf("decision absent from admission audit: %+v", got)
	}
}

func TestReviewUsesEachUsersConnection(t *testing.T) {
	s, alice, v, _ := writeFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeJSON(w, `{"head":{"sha":"`+strings.Repeat("a", 40)+`"}}`)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/repos/alice/repo/pulls/7/reviews" {
			t.Errorf("wrong request %s %s", r.Method, r.URL)
		}
		var input ReviewInput
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			return
		}
		if input.Event != "APPROVE" {
			t.Error("expected approval")
		}
		login := "alice"
		if r.Header.Get("Authorization") == "Bearer bob-access" {
			login = "bob"
		}
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, `{"id":4,"user":{"login":"`+login+`"}}`)
	})
	s.cfg.Include = []string{"alice/repo"}
	bob := turn.WithIdentity(t.Context(), turn.Identity{Principal: identity.User("bob"), UserID: "bob"})
	key := seed(bob, t, v, time.Now().Add(time.Hour))
	p, err := v.Get(bob, "github", key)
	if err != nil {
		t.Fatal(err)
	}
	p.AccessToken = "bob-access"
	p.ConnectorData = []byte(`{"connected":true,"login":"bob","write_access":true}`)
	if err := v.Put(bob, p); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		ctx  context.Context
	}{{"alice", alice}, {"bob", bob}} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := s.Review(tc.ctx, "alice", "repo", 7, ReviewInput{Event: "APPROVE", CommitID: strings.Repeat("a", 40)})
			if err != nil || result.User.Login != tc.name {
				t.Fatalf("review login %+v %v", result, err)
			}
		})
	}
}

func TestReviewEventsAndInlineValidation(t *testing.T) {
	for _, event := range []string{"COMMENT", "APPROVE", "REQUEST_CHANGES"} {
		t.Run(event, func(t *testing.T) {
			s, ctx, _, _ := writeFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					writeJSON(w, `{"head":{"sha":"`+strings.Repeat("a", 40)+`"}}`)
					return
				}
				var got ReviewInput
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
					t.Error(err)
					return
				}
				if got.Event != event || got.Comments[0].Side != "LEFT" || got.CommitID != strings.Repeat("a", 40) {
					t.Errorf("review %+v", got)
				}
				w.WriteHeader(http.StatusCreated)
				writeJSON(w, `{"id":3}`)
			})
			if _, err := s.Review(ctx, "alice", "repo", 7, ReviewInput{Event: event, Body: "Review", CommitID: strings.Repeat("a", 40), Comments: []InlineComment{{Path: "a.go", Line: 1, Side: "LEFT", Body: "Finding"}}}); err != nil {
				t.Fatal(err)
			}
		})
	}
	invalid := []struct {
		name  string
		input ReviewInput
	}{
		{"pending", ReviewInput{Event: "PENDING"}},
		{"missing body", ReviewInput{Event: "REQUEST_CHANGES"}},
		{"invalid sha", ReviewInput{Event: "APPROVE", CommitID: "main"}},
		{"approve without commit", ReviewInput{Event: "APPROVE", Body: "ok"}},
		{"request changes without commit", ReviewInput{Event: "REQUEST_CHANGES", Body: "no"}},
		{"inline without commit", ReviewInput{Event: "APPROVE", Comments: []InlineComment{{Path: "a.go", Line: 1, Side: "RIGHT", Body: "finding"}}}},
		{"invalid path", ReviewInput{Event: "APPROVE", CommitID: strings.Repeat("a", 40), Comments: []InlineComment{{Path: "../a", Line: 1, Side: "RIGHT", Body: "finding"}}}},
		{"invalid line", ReviewInput{Event: "APPROVE", CommitID: strings.Repeat("a", 40), Comments: []InlineComment{{Path: "a", Side: "RIGHT", Body: "finding"}}}},
		{"invalid side", ReviewInput{Event: "APPROVE", CommitID: strings.Repeat("a", 40), Comments: []InlineComment{{Path: "a", Line: 1, Side: "BOTH", Body: "finding"}}}},
		{"oversized body", ReviewInput{Event: "APPROVE", Body: strings.Repeat("x", MaxWriteBytes+1)}},
		{"too many inline comments", ReviewInput{Event: "APPROVE", Comments: make([]InlineComment, MaxInlineComments+1)}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			s, ctx, _, _ := writeFixture(t, func(http.ResponseWriter, *http.Request) { t.Error("invalid review reached GitHub") })
			if _, err := s.Review(ctx, "alice", "repo", 7, tc.input); err == nil {
				t.Fatal("invalid review accepted")
			}
		})
	}
}

func TestReviewBoundToReviewedHead(t *testing.T) {
	head, stale := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for _, tc := range []struct {
		name, commit string
		wantPost     bool
	}{{"moved head refused before post", stale, false}, {"matching head posts commit_id", head, true}} {
		t.Run(tc.name, func(t *testing.T) {
			posted := ""
			s, ctx, _, _ := writeFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					writeJSON(w, `{"head":{"sha":"`+head+`"}}`)
					return
				}
				var got ReviewInput
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
					t.Error(err)
				}
				posted = got.CommitID
				w.WriteHeader(http.StatusCreated)
				writeJSON(w, `{"id":5}`)
			})
			_, err := s.Review(ctx, "alice", "repo", 7, ReviewInput{Event: "APPROVE", CommitID: tc.commit})
			if tc.wantPost != (err == nil) || tc.wantPost != (posted == tc.commit) {
				t.Fatalf("err=%v posted=%q", err, posted)
			}
		})
	}
}

func TestWriteErrorsAndAuditFailure(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		body, want string
	}{
		{"old permission", http.StatusForbidden, "access-secret", "reconnect"},
		{"unauthorised", http.StatusUnauthorized, "access-secret", "reconnect"},
		{"redirect", http.StatusFound, "access-secret", "HTTP 302"},
		{"invalid result", http.StatusCreated, `{}`, "inspect GitHub"},
		{"provider failure", http.StatusInternalServerError, "access-secret", "HTTP 500"},
		{"oversized result", http.StatusCreated, strings.Repeat("x", responseLimit+1), "inspect GitHub"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			s, ctx, _, entries := writeFixture(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Location", "https://evil.example")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			if _, err := s.Comment(ctx, "alice", "repo", 7, "hello"); err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "access-secret") {
				t.Fatalf("write error: %v", err)
			}
			if calls != 1 || len(*entries) != 2 {
				t.Fatalf("requests=%d audit=%+v", calls, *entries)
			}
		})
	}
	t.Run("audit admission fails closed", func(t *testing.T) {
		s, ctx, _, _ := writeFixture(t, func(http.ResponseWriter, *http.Request) { t.Error("write sent despite audit failure") })
		s.cfg.Audit = func(context.Context, types.AuditEntry) error { return errors.New("audit failed") }
		if _, err := s.Comment(ctx, "alice", "repo", 7, "hello"); err == nil || !strings.Contains(err.Error(), "nothing sent") {
			t.Fatalf("audit %v", err)
		}
	})
	t.Run("outcome audit failure reports uncertainty", func(t *testing.T) {
		s, ctx, _, _ := writeFixture(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusCreated)
			writeJSON(w, `{"id":4}`)
		})
		audits := 0
		s.cfg.Audit = func(context.Context, types.AuditEntry) error {
			audits++
			if audits == 2 {
				return errors.New("audit failed")
			}
			return nil
		}
		out, err := s.Comment(ctx, "alice", "repo", 7, "hello")
		if err == nil || out.ID != 4 || !strings.Contains(err.Error(), "may have completed") {
			t.Fatalf("uncertain %+v %v", out, err)
		}
	})
}
