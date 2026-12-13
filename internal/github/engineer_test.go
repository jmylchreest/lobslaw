package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type engineerAPI struct {
	t              *testing.T
	head           string
	defaultBranch  string
	protected      bool
	missingBase    bool
	refConflict    bool
	moveAfterBlobs bool
	writes         []string
	entries        *[]types.AuditEntry
}

func engineerFixture(t *testing.T) (*Service, context.Context, *engineerAPI) {
	t.Helper()
	api := &engineerAPI{t: t, head: strings.Repeat("a", headSHABytes), defaultBranch: "main"}
	s, ctx, _, entries := writeFixture(t, api.serve)
	api.entries = entries
	return s, ctx, api
}

func (api *engineerAPI) serve(w http.ResponseWriter, r *http.Request) {
	t := api.t
	if r.Header.Get("Authorization") != "Bearer access-secret" {
		t.Error("wrong token")
	}
	path := strings.TrimPrefix(r.URL.Path, "/repos/alice/repo")
	if r.Method == http.MethodGet {
		api.serveRead(w, path)
		return
	}
	if len(*api.entries) != len(api.writes)*2+1 || (*api.entries)[len(*api.entries)-1].Effect != types.EffectRequireConfirmation {
		t.Error("write sent before admission audit")
	}
	api.writes = append(api.writes, r.Method+" "+path)
	var input map[string]any
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		t.Error(err)
		return
	}
	switch path {
	case "/git/refs":
		if input["ref"] != "refs/heads/hob/_user/alice/fix" || input["sha"] != api.head {
			t.Errorf("branch %+v", input)
		}
		writeJSON(w, `{"object":{"sha":"`+api.head+`"}}`)
	case "/git/blobs", "/git/trees", "/git/commits":
		api.serveObjects(w, path, input)
	case "/git/refs/heads/hob/_user/alice/fix":
		if r.Method != http.MethodPatch || input["force"] != false || input["sha"] != strings.Repeat("e", headSHABytes) {
			t.Errorf("unsafe ref update %+v", input)
		}
		if api.refConflict {
			w.WriteHeader(http.StatusUnprocessableEntity)
			return
		}
		api.head = strings.Repeat("e", headSHABytes)
		writeJSON(w, `{"object":{"sha":"`+api.head+`"}}`)
	case "/pulls":
		if input["head"] != "hob/_user/alice/fix" || input["base"] != "main" || input["title"] != "Fix" || input["body"] != "Details" || len(input) != 4 {
			t.Errorf("pull request %+v", input)
		}
		writeJSON(w, `{"id":643,"number":7,"html_url":"https://github.com/alice/repo/pull/7"}`)
	default:
		t.Errorf("unexpected write %s", path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (api *engineerAPI) serveRead(w http.ResponseWriter, path string) {
	t := api.t
	switch {
	case path == "":
		writeJSON(w, `{"default_branch":"`+api.defaultBranch+`"}`)
	case path == "/git/commits/"+strings.Repeat("a", headSHABytes):
		writeJSON(w, `{"tree":{"sha":"`+strings.Repeat("b", headSHABytes)+`"}}`)
	case strings.HasPrefix(path, "/branches/"):
		if api.missingBase && path == "/branches/main" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		data, err := json.Marshal(map[string]any{"protected": api.protected, "commit": map[string]string{"sha": api.head}})
		if err != nil {
			t.Error(err)
		}
		writeJSON(w, string(data))
	default:
		t.Errorf("unexpected read %s", path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (api *engineerAPI) serveObjects(w http.ResponseWriter, path string, input map[string]any) {
	t := api.t
	switch path {
	case "/git/blobs":
		if input["encoding"] != "utf-8" || input["content"] != "hello\n" {
			t.Errorf("blob %+v", input)
		}
		if api.moveAfterBlobs {
			api.head = strings.Repeat("f", headSHABytes)
		}
		writeJSON(w, `{"sha":"`+strings.Repeat("c", headSHABytes)+`"}`)
	case "/git/trees":
		if input["base_tree"] != strings.Repeat("b", headSHABytes) {
			t.Errorf("base tree %+v", input)
		}
		entries, ok := input["tree"].([]any)
		if !ok || len(entries) != 2 {
			t.Errorf("tree %+v", input)
			return
		}
		first, ok := entries[0].(map[string]any)
		if !ok || first["path"] != "src/file.go" || first["mode"] != gitFileMode || first["type"] != "blob" || first["sha"] != strings.Repeat("c", headSHABytes) {
			t.Errorf("file %+v", first)
		}
		deleted, ok := entries[1].(map[string]any)
		if !ok || deleted["path"] != "old.txt" || deleted["sha"] != nil {
			t.Errorf("deletion %+v", deleted)
		}
		writeJSON(w, `{"sha":"`+strings.Repeat("d", headSHABytes)+`"}`)
	case "/git/commits":
		parents, ok := input["parents"].([]any)
		if !ok || len(parents) != 1 || parents[0] != strings.Repeat("a", headSHABytes) || input["tree"] != strings.Repeat("d", headSHABytes) || input["message"] != "Fix" {
			t.Errorf("commit %+v", input)
		}
		writeJSON(w, `{"sha":"`+strings.Repeat("e", headSHABytes)+`"}`)
	}
}

func engineerFiles() []CommitFile {
	return []CommitFile{{Path: "src/file.go", Content: new("hello\n")}, {Path: "old.txt", Delete: true}}
}

func TestEngineerBranchCommitPullRequest(t *testing.T) {
	s, ctx, api := engineerFixture(t)
	branch, err := s.CreateBranch(ctx, "alice", "repo", "fix", api.head)
	if err != nil || branch.Branch != "hob/_user/alice/fix" || branch.SHA != api.head {
		t.Fatalf("branch %+v %v", branch, err)
	}
	commit, err := s.Commit(ctx, "alice", "repo", branch.Branch, branch.SHA, "Fix", engineerFiles())
	if err != nil || commit.Branch != branch.Branch || commit.SHA != strings.Repeat("e", headSHABytes) {
		t.Fatalf("commit %+v %v", commit, err)
	}
	pr, err := s.OpenPullRequest(ctx, "alice", "repo", branch.Branch, "main", commit.SHA, "Fix", "Details")
	if err != nil || pr.Number != 7 || pr.URL != "https://github.com/alice/repo/pull/7" {
		t.Fatalf("pr %+v %v", pr, err)
	}
	if len(api.writes) != 6 || len(*api.entries) != 12 {
		t.Fatalf("writes=%v audits=%+v", api.writes, *api.entries)
	}
	for _, entry := range *api.entries {
		if entry.ActorScope != "user:alice" || !strings.HasPrefix(entry.Target, "alice/repo") || !slices.Contains(entry.Argv, branch.Branch) {
			t.Errorf("audit %+v", entry)
		}
		if entry.Effect == types.EffectAllow && entry.ResultHash == "" {
			t.Errorf("missing result %+v", entry)
		}
	}
	if last := (*api.entries)[11]; last.Target != "alice/repo#7" {
		t.Fatalf("PR number absent %+v", last)
	}
}

func TestEngineerBranchNamesAndCallerPrefixes(t *testing.T) {
	s, ctx, api := engineerFixture(t)
	for _, branch := range []string{"", "../x", "/x", "-x", "a@{x", "a\nb", "a b", "a~b", "a^b", "a:b", "a?b", "a*b", "a[b", `a\b`, "x.lock", "x/", ".x", "a//b", "x.", "a.lock/x", "refs/heads/x", "hob/other/x", strings.Repeat("x", MaxBranchBytes)} {
		t.Run(branch, func(t *testing.T) {
			if _, err := s.CreateBranch(ctx, "alice", "repo", branch, api.head); err == nil {
				t.Fatal("bad branch accepted")
			}
		})
	}
	if _, err := s.CreateBranch(ctx, "alice", "repo", "ok", "main"); err == nil {
		t.Fatal("non-SHA base accepted")
	}
	prefixes := map[string]bool{}
	for _, caller := range []string{"alice", "a/b", "a_2fb", "a.b", "a b", "a@{b", "a\\b"} {
		t.Run("caller "+caller, func(t *testing.T) {
			ctx := turn.WithIdentity(t.Context(), turn.Identity{Principal: identity.User(caller)})
			prefix, err := branchPrefix(ctx)
			if err != nil || !validBranch(prefix+"fix") || prefixes[prefix] {
				t.Fatalf("unsafe or colliding prefix %q %v", prefix, err)
			}
			prefixes[prefix] = true
		})
	}
	bot := turn.WithIdentity(t.Context(), turn.Identity{Principal: identity.Bot("engineer"), BotID: "engineer", BotOwner: identity.User("alice")})
	if prefix, err := branchPrefix(bot); err != nil || prefix != "hob/engineer/" {
		t.Fatalf("bot prefix %q %v", prefix, err)
	}
	for _, name := range []string{"_user", "alice"} {
		other := turn.WithIdentity(t.Context(), turn.Identity{Principal: identity.Bot(name), BotID: name, BotOwner: identity.User("alice")})
		if prefix, err := branchPrefix(other); err != nil || strings.HasPrefix(prefix, "hob/_user/") {
			t.Fatalf("bot %q reaches the user namespace: %q %v", name, prefix, err)
		}
	}
	for _, principal := range []identity.Principal{"", "chat:one", "service:one", "bot:one"} {
		if _, err := branchPrefix(turn.WithIdentity(t.Context(), turn.Identity{Principal: principal})); err == nil {
			t.Fatalf("non-owner %q accepted", principal)
		}
	}
	if len(api.writes) != 0 {
		t.Fatal("invalid branch wrote to GitHub")
	}
}

func TestEngineerCommitGuardsBeforeWrites(t *testing.T) {
	largeTree := make([]CommitFile, MaxCommitFiles)
	for i := range largeTree {
		largeTree[i] = CommitFile{Path: strings.Repeat("a", 1250) + strconv.Itoa(i), Content: new("")}
	}
	for _, tc := range []struct {
		name, branch, head string
		files              []CommitFile
		configure          func(*Service, *engineerAPI)
	}{
		{name: "unprefixed", branch: "main"},
		{name: "other caller", branch: "hob/_user/bob/fix"},
		{name: "default branch", configure: func(_ *Service, a *engineerAPI) { a.defaultBranch = "hob/_user/alice/fix" }},
		{name: "protected branch", configure: func(_ *Service, a *engineerAPI) { a.protected = true }},
		{name: "stale head", head: strings.Repeat("f", headSHABytes)},
		{name: "short head", head: "abc"},
		{name: "excluded", configure: func(s *Service, _ *engineerAPI) { s.cfg.Exclude = []string{"alice/repo"} }},
		{name: "policy denied", configure: func(s *Service, _ *engineerAPI) {
			s.cfg.RepositoryAccess = func(context.Context, string) error { return ErrRepositoryExcluded }
		}},
		{name: "no audit", configure: func(s *Service, _ *engineerAPI) { s.cfg.Audit = nil }},
		{name: "too many", files: make([]CommitFile, MaxCommitFiles+1)},
		{name: "empty files", files: []CommitFile{}},
		{name: "encoded tree", files: largeTree},
		{name: "oversized", files: []CommitFile{{Path: "a", Content: new(strings.Repeat("x", MaxCommitBytes+1))}}},
		{name: "aggregate bytes", files: []CommitFile{{Path: "a", Content: new(strings.Repeat("x", MaxCommitBytes/2))}, {Path: "b", Content: new(strings.Repeat("x", MaxCommitBytes/2))}}},
		{name: "encoded blob", files: []CommitFile{{Path: "a", Content: new(strings.Repeat("\t", MaxCommitBytes/2))}}},
		{name: "binary", files: []CommitFile{{Path: "a", Content: new("\x00")}}},
		{name: "invalid UTF-8", files: []CommitFile{{Path: "a", Content: new("\xff")}}},
		{name: "missing content", files: []CommitFile{{Path: "a"}}},
		{name: "content and delete", files: []CommitFile{{Path: "a", Content: new("x"), Delete: true}}},
		{name: "duplicate paths", files: []CommitFile{{Path: "a", Delete: true}, {Path: "a", Content: new("x")}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, ctx, api := engineerFixture(t)
			branch, head, files := tc.branch, tc.head, tc.files
			if branch == "" {
				branch = "hob/_user/alice/fix"
			}
			if head == "" {
				head = api.head
			}
			if files == nil {
				files = engineerFiles()
			}
			if tc.configure != nil {
				tc.configure(s, api)
			}
			if _, err := s.Commit(ctx, "alice", "repo", branch, head, "Fix", files); err == nil || len(api.writes) != 0 {
				t.Fatalf("guard failed: writes=%v err=%v", api.writes, err)
			}
		})
	}
	for _, path := range []string{"/a", "../a", "x/../a", "a/.git/config", ".GIT/config", "a//b", `C:\a`, "a\x00", strings.Repeat("a", MaxCommitPathBytes+1)} {
		t.Run("path "+path, func(t *testing.T) {
			s, ctx, api := engineerFixture(t)
			if _, err := s.Commit(ctx, "alice", "repo", "hob/_user/alice/fix", api.head, "Fix", []CommitFile{{Path: path, Delete: true}}); err == nil || len(api.writes) != 0 {
				t.Fatalf("path accepted: writes=%v err=%v", api.writes, err)
			}
		})
	}
}

func TestEngineerHeadChangesAndNonFastForward(t *testing.T) {
	for _, name := range []string{"moved head", "non fast forward"} {
		t.Run(name, func(t *testing.T) {
			s, ctx, api := engineerFixture(t)
			api.moveAfterBlobs = name == "moved head"
			api.refConflict = name == "non fast forward"
			if _, err := s.Commit(ctx, "alice", "repo", "hob/_user/alice/fix", api.head, "Fix", engineerFiles()); err == nil {
				t.Fatal("conflict accepted")
			}
			want := 3
			if api.refConflict {
				want = 4
			}
			if len(api.writes) != want {
				t.Fatalf("writes repeated or ref changed: %v", api.writes)
			}
		})
	}
}

func TestEngineerPullRequestGuards(t *testing.T) {
	for _, name := range []string{"stale head", "unprefixed", "other caller", "missing base", "invalid base", "excluded"} {
		t.Run(name, func(t *testing.T) {
			s, ctx, api := engineerFixture(t)
			branch, base, head := "hob/_user/alice/fix", "main", api.head
			switch name {
			case "stale head":
				head = strings.Repeat("f", headSHABytes)
			case "unprefixed":
				branch = "fix"
			case "other caller":
				branch = "hob/_user/bob/fix"
			case "missing base":
				api.missingBase = true
			case "invalid base":
				base = "../main"
			case "excluded":
				s.cfg.Exclude = []string{"alice/repo"}
			}
			if _, err := s.OpenPullRequest(ctx, "alice", "repo", branch, base, head, "Fix", "Details"); err == nil || len(api.writes) != 0 {
				t.Fatalf("guard failed writes=%v %v", api.writes, err)
			}
		})
	}
}

func TestEngineerCancelledWriteAuditsWithoutRetry(t *testing.T) {
	s, ctx, api := engineerFixture(t)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	audits := 0
	s.cfg.Audit = func(auditCtx context.Context, entry types.AuditEntry) error {
		audits++
		if audits == 1 {
			cancel()
			return nil
		}
		if auditCtx.Err() != nil || entry.Effect != types.EffectDeny {
			t.Error("cancelled outcome audit not detached")
		}
		return nil
	}
	if _, err := s.CreateBranch(ctx, "alice", "repo", "fix", api.head); err == nil || !strings.Contains(err.Error(), "unknown") || audits != 2 || len(api.writes) != 0 {
		t.Fatalf("cancelled audits=%d writes=%v err=%v", audits, api.writes, err)
	}
}

func TestEngineerAuditFailureStopsWrites(t *testing.T) {
	s, ctx, api := engineerFixture(t)
	s.cfg.Audit = func(context.Context, types.AuditEntry) error { return errors.New("unavailable") }
	if _, err := s.Commit(ctx, "alice", "repo", "hob/_user/alice/fix", api.head, "Fix", engineerFiles()); err == nil || len(api.writes) != 0 {
		t.Fatalf("unaudited write %v %v", api.writes, err)
	}
}

func TestEngineerLegacyConnectionAndPermissions(t *testing.T) {
	for _, legacy := range []bool{true, false} {
		t.Run(strconv.FormatBool(legacy), func(t *testing.T) {
			writes := []string{}
			head := strings.Repeat("a", headSHABytes)
			s, ctx, credentials, _ := writeFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					switch {
					case r.URL.Path == "/repos/alice/repo":
						writeJSON(w, `{"default_branch":"main"}`)
					case strings.Contains(r.URL.Path, "/branches/"):
						writeJSON(w, `{"protected":false,"commit":{"sha":"`+head+`"}}`)
					case strings.Contains(r.URL.Path, "/git/commits/"):
						writeJSON(w, `{"tree":{"sha":"`+head+`"}}`)
					default:
						writeJSON(w, `[]`)
					}
					return
				}
				writes = append(writes, r.URL.Path)
				if strings.Contains(r.URL.Path, "/git/") {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				writeJSON(w, `{"id":1,"number":7,"html_url":"https://github.com/alice/repo/pull/7"}`)
			})
			if legacy {
				seed(ctx, t, credentials, time.Now().Add(time.Hour))
			}
			if _, err := s.PullRequests(ctx, "alice", "repo", ""); err != nil {
				t.Fatal(err)
			}
			if _, err := s.CreateBranch(ctx, "alice", "repo", "fix", head); err == nil || !strings.Contains(err.Error(), "reconnect") {
				t.Fatalf("Contents permission: %v", err)
			}
			if _, err := s.Commit(ctx, "alice", "repo", "hob/_user/alice/fix", head, "Fix", engineerFiles()); err == nil || !strings.Contains(err.Error(), "reconnect") {
				t.Fatalf("Contents permission: %v", err)
			}
			out, err := s.OpenPullRequest(ctx, "alice", "repo", "hob/_user/alice/fix", "main", head, "Fix", "Details")
			if legacy {
				if err == nil || !strings.Contains(err.Error(), "reconnect") || len(writes) != 0 {
					t.Fatalf("legacy wrote: %v %v", writes, err)
				}
			} else if err != nil || out.Number != 7 || len(writes) != 3 {
				t.Fatalf("PR required Contents write: %+v %v writes=%v", out, err, writes)
			}
		})
	}
}
