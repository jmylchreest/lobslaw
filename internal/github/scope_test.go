package github

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestRepositoryScope checks every repository tool before any provider request.
func TestRepositoryScope(t *testing.T) {
	for _, tc := range []struct {
		name    string
		owner   string
		repo    string
		include []string
		exclude []string
		allowed bool
	}{
		{name: "own", owner: "alice", repo: "repo", allowed: true},
		{name: "other", owner: "bob", repo: "public"},
		{name: "exact", owner: "bob", repo: "public", include: []string{"bob/public"}, allowed: true},
		{name: "wildcard", owner: "acme", repo: "repo", include: []string{"acme/*"}, allowed: true},
		{name: "exact-other-repo", owner: "bob", repo: "private", include: []string{"bob/public"}},
		{name: "exclude-own", owner: "alice", repo: "secret", exclude: []string{"alice/secret"}},
		{name: "exclude-include", owner: "acme", repo: "secret", include: []string{"acme/*"}, exclude: []string{"acme/secret"}},
		{name: "exclude-wildcard", owner: "acme", repo: "repo", include: []string{"acme/repo"}, exclude: []string{"acme/*"}},
		{name: "own-case", owner: "ALIce", repo: "RePo", allowed: true},
		{name: "include-case", owner: "AcMe", repo: "RePo", include: []string{"aCME/rEpO"}, allowed: true},
		{name: "wildcard-case", owner: "AcMe", repo: "RePo", include: []string{"aCME/*"}, allowed: true},
		{name: "exclude-case", owner: "ALICE", repo: "SECRET", exclude: []string{"Alice/Secret"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			svc, ctx, vault := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.WriteHeader(http.StatusNotFound)
			})
			// Expiry ensures a refusal also prevents token refresh traffic.
			seed(ctx, t, vault, time.Now().Add(-time.Hour))
			svc.cfg.Include, svc.cfg.Exclude = tc.include, tc.exclude
			for _, call := range []func() error{
				func() error { _, err := svc.PullRequests(ctx, tc.owner, tc.repo, ""); return err },
				func() error { _, err := svc.PullRequest(ctx, tc.owner, tc.repo, 7); return err },
				func() error { _, err := svc.PullRequestDiff(ctx, tc.owner, tc.repo, 7, ""); return err },
				func() error { _, err := svc.File(ctx, tc.owner, tc.repo, "file.txt", ""); return err },
				func() error { _, err := svc.PullRequestTimeline(ctx, tc.owner, tc.repo, 7); return err },
			} {
				if tc.allowed {
					seed(ctx, t, vault, time.Now().Add(time.Hour))
				}
				before := calls
				err := call()
				if tc.allowed {
					if calls != before+1 || err == nil || !strings.Contains(err.Error(), "not found, or not granted") {
						t.Fatalf("allowed repository did not reach GitHub: calls=%d error=%v", calls-before, err)
					}
				} else if calls != before || err == nil || err.Error() != "github: repository is outside this node's GitHub scope" {
					t.Fatalf("scope refusal: calls=%d error=%v", calls-before, err)
				}
			}
		})
	}
}

// TestScopeLoginFailsClosed checks missing, unreadable and malformed credential data.
func TestScopeLoginFailsClosed(t *testing.T) {
	for _, data := range []string{"", `{`, `null`, `{}`, `{"login":""}`, `{"login":42}`, `{"login":"*"}`, `{"login":"../alice"}`} {
		t.Run(data, func(t *testing.T) {
			svc, ctx, vault := fixture(t, func(http.ResponseWriter, *http.Request) { t.Error("invalid login reached GitHub") })
			key := seed(ctx, t, vault, time.Now().Add(-time.Hour))
			vault.records[key].ConnectorData = []byte(data)
			svc.cfg.Include = []string{"acme/*"}
			for _, call := range []func() error{
				func() error { _, err := svc.Repos(ctx); return err },
				func() error { _, err := svc.File(ctx, "alice", "repo", "file", ""); return err },
				func() error { _, err := svc.File(ctx, "acme", "repo", "file", ""); return err },
			} {
				if err := call(); err == nil || !strings.Contains(err.Error(), "reconnect with /github connect") {
					t.Fatalf("missing reconnect error: %v", err)
				}
			}
		})
	}
}

// TestScopeUsesStoredLogin checks that the local user cannot supply the GitHub login.
func TestScopeUsesStoredLogin(t *testing.T) {
	calls := 0
	svc, ctx, vault := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		writeJSON(w, `[]`)
	})
	key := seed(ctx, t, vault, time.Now().Add(time.Hour))
	vault.records[key].ConnectorData, _ = json.Marshal(Status{Connected: true, Login: "different-gh"})
	if _, err := svc.PullRequests(ctx, "alice", "repo", ""); err == nil || calls != 0 {
		t.Fatalf("local identity used as GitHub login: %v", err)
	}
	if _, err := svc.PullRequests(ctx, "different-gh", "repo", ""); err != nil || calls != 1 {
		t.Fatalf("stored login refused: %v", err)
	}
	vault.records[key].ConnectorData, _ = json.Marshal(Status{Connected: true, Login: "alice"})
	if _, err := svc.PullRequests(ctx, "different-gh", "repo", ""); err == nil || calls != 1 {
		t.Fatalf("stale login used after credential change: %v", err)
	}
	if _, err := svc.PullRequests(ctx, "alice", "repo", ""); err != nil || calls != 2 {
		t.Fatalf("updated login refused: %v", err)
	}
}

// TestReposScope checks filtering before repository names leave the service.
func TestReposScope(t *testing.T) {
	svc, ctx, vault := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/user/installations" {
			writeJSON(w, `{"installations":[{"id":42}]}`)
			return
		}
		writeJSON(w, `{"repositories":[{"full_name":"ALICE/own"},{"full_name":"alice/secret"},{"full_name":"acme/one"},{"full_name":"acme/secret"},{"full_name":"bob/public"},{"full_name":"bob/private"},{"full_name":"malformed"},{"full_name":"alice/repo/extra"}]}`)
	})
	seed(ctx, t, vault, time.Now().Add(time.Hour))
	svc.cfg.Include = []string{"Acme/*", "BOB/PUBLIC"}
	svc.cfg.Exclude = []string{"ALICE/secret", "acme/SECRET"}
	out, err := svc.Repos(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, repo := range out.Repositories {
		names = append(names, repo.FullName)
	}
	if got := strings.Join(names, ","); got != "ALICE/own,acme/one,bob/public" {
		t.Fatalf("unexpected inventory: %s", got)
	}
}

// TestScopeCredentialReadFailure checks that a missing credential cannot reach GitHub.
func TestScopeCredentialReadFailure(t *testing.T) {
	svc, ctx, _ := fixture(t, func(http.ResponseWriter, *http.Request) { t.Error("missing credential reached GitHub") })
	for _, call := range []func(context.Context) error{
		func(ctx context.Context) error { _, err := svc.Repos(ctx); return err },
		func(ctx context.Context) error { _, err := svc.PullRequests(ctx, "alice", "repo", ""); return err },
	} {
		if err := call(ctx); err == nil || !strings.Contains(err.Error(), "reconnect with /github connect") {
			t.Fatalf("missing reconnect error: %v", err)
		}
	}
}

// TestReposSkipsOutOfScopeInstallations checks that listing fetches only installations the scope can admit.
func TestReposSkipsOutOfScopeInstallations(t *testing.T) {
	fetched := map[string]bool{}
	svc, ctx, vault := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/user/installations" {
			writeJSON(w, `{"installations":[{"id":1,"account":{"login":"ALICE"}},{"id":2,"account":{"login":"bob"}},{"id":3,"account":{"login":"acme"}},{"id":4,"account":{"login":"secretorg"}},{"id":5}]}`)
			return
		}
		fetched[strings.Split(r.URL.Path, "/")[3]] = true
		writeJSON(w, `{"repositories":[]}`)
	})
	seed(ctx, t, vault, time.Now().Add(time.Hour))
	svc.cfg.Include = []string{"acme/one", "secretorg/*"}
	svc.cfg.Exclude = []string{"SecretOrg/*"}
	if _, err := svc.Repos(ctx); err != nil {
		t.Fatal(err)
	}
	// Own login, an included owner, and an installation without an account are fetched.
	for id, want := range map[string]bool{"1": true, "2": false, "3": true, "4": false, "5": true} {
		if fetched[id] != want {
			t.Fatalf("installation %s fetched=%v, want %v", id, fetched[id], want)
		}
	}
}
