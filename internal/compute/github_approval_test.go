package compute

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestGitHubWriteApproval(t *testing.T) {
	for _, tc := range []struct {
		name, subject, action, repo, effect string
		mode                                types.ExposedActions
		flagged                             bool
		exposed, allow, deny                bool
	}{
		{name: "clean asks"},
		{name: "exposed asks", exposed: true},
		{name: "broad rule asks", subject: "*", action: "github:*", repo: "*", effect: "allow", exposed: true},
		{name: "wrong repository asks", subject: "user:bot:reviewer", action: "github:comment", repo: "alice/other", effect: "allow", exposed: true},
		{name: "wrong action asks", subject: "user:bot:reviewer", action: "github:merge", repo: "alice/repo", effect: "allow", exposed: true},
		{name: "off still asks", mode: types.ExposedActionsOff, exposed: true},
		{name: "deny exposure overrides exact grant", mode: types.ExposedActionsDeny, subject: "user:bot:reviewer", action: "github:comment", repo: "alice/repo", effect: "allow", exposed: true, deny: true},
		{name: "flagged work still asks", flagged: true, subject: "user:bot:reviewer", action: "github:comment", repo: "alice/repo", effect: "allow", exposed: true},
		{name: "wrong bot asks", subject: "user:bot:other", action: "github:comment", repo: "alice/repo", effect: "allow", exposed: true},
		{name: "exact bot grant", subject: "user:bot:reviewer", action: "github:comment", repo: "alice/repo", effect: "allow", exposed: true, allow: true},
		{name: "deny beats approval", subject: "user:bot:reviewer", action: "github:comment", repo: "alice/repo", effect: "deny", exposed: true, deny: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rules := []*pb.PolicyRule{}
			if tc.effect != "" {
				rules = append(rules, &pb.PolicyRule{Id: "rule", Subject: tc.subject, Action: tc.action, Resource: tc.repo, Effect: tc.effect})
			}
			e, _ := gatedExecutor(t, rules...)
			ctx := turn.WithIdentity(turn.WithProvenance(t.Context(), turn.ProvenanceDerived), turn.Identity{Principal: identity.Bot("reviewer"), BotID: "reviewer", BotOwner: identity.User("alice"), UserID: "bot:reviewer"})
			turn.IncludeExposure(ctx, tc.exposed)
			ctx = context.WithValue(ctx, exposedActionsKey{}, tc.mode)
			if tc.flagged {
				ctx = turn.WithRestrictions(ctx, &pb.WorkRestrictions{Flagged: true})
			}
			args := map[string]string{"owner": "Alice", "repo": "Repo", "number": "7", "body": "hello"}
			claims := &types.Claims{UserID: "bot:reviewer"}
			if tc.deny {
				approval, err := githubApprovalResource("github_comment", "alice/repo", args)
				if err != nil {
					t.Fatal(err)
				}
				ctx = WithTurnApproval(ctx, "github:comment", approval)
			}
			err := e.checkGitHubWrite(ctx, claims, "github_comment", args)
			if tc.allow {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if tc.deny {
				if !errors.Is(err, ErrPolicyDenied) {
					t.Fatalf("deny %v", err)
				}
				return
			}
			var req *ConfirmationRequest
			if !errors.As(err, &req) || req.Action != "github:comment" || !strings.HasPrefix(req.Resource, "alice/repo#7 sha256:") || req.Grantable || !strings.Contains(req.Summary, "hello") {
				t.Fatalf("confirmation %v", err)
			}
			for _, changed := range []map[string]string{
				{"owner": "Alice", "repo": "Repo", "number": "8", "body": "hello"},
				{"owner": "Alice", "repo": "Repo", "number": "7", "body": "changed"},
			} {
				if err := e.checkGitHubWrite(WithTurnApproval(ctx, req.Action, req.Resource), claims, "github_comment", changed); !errors.Is(err, ErrRequireConfirm) {
					t.Fatalf("approval spent on a different write %v: %v", changed, err)
				}
			}
			approved := WithTurnApproval(ctx, req.Action, req.Resource)
			if err := e.checkGitHubWrite(approved, claims, "github_comment", args); err != nil {
				t.Fatal(err)
			}
			if err := e.checkGitHubWrite(approved, claims, "github_comment", args); !errors.Is(err, ErrRequireConfirm) {
				t.Fatalf("approval reused: %v", err)
			}
			long := map[string]string{"owner": "Alice", "repo": "Repo", "number": "7", "body": strings.Repeat("x", githubApprovalPreviewBytes+1)}
			if err := e.checkGitHubWrite(ctx, claims, "github_comment", long); err == nil || errors.As(err, &req) {
				t.Fatalf("oversized body not refused: %v", err)
			}
		})
	}
}

func TestGitHubRolesFilterTools(t *testing.T) {
	all := []Tool{{Name: "github_file"}, {Name: "github_comment"}, {Name: "github_review"}, {Name: "github_merge"}, {Name: "github_create_branch"}, {Name: "github_commit"}, {Name: "github_open_pull_request"}}
	for _, tc := range []struct {
		name  string
		tools []string
		want  int
	}{
		{"ungranted", nil, 1}, {"engineer", []string{"github_file", "github_create_branch", "github_commit", "github_open_pull_request"}, 4}, {"reviewer", []string{"github_file", "github_comment", "github_review"}, 3}, {"maintainer", []string{"github_file", "github_merge"}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := (&BotProfile{Tools: tc.tools}).FilterTools(all)
			if len(got) != tc.want {
				t.Fatalf("offered %+v", got)
			}
			for _, tool := range got {
				if tc.name == "reviewer" && tool.Name == "github_merge" {
					t.Fatal("reviewer offered merge")
				}
			}
		})
	}
}

func TestGitHubEngineerApprovalBindsEveryField(t *testing.T) {
	for _, name := range []string{"github_create_branch", "github_commit", "github_open_pull_request"} {
		t.Run(name, func(t *testing.T) {
			e, _ := gatedExecutor(t)
			claims := &types.Claims{UserID: "alice"}
			args := map[string]string{"owner": "alice", "repo": "repo", "branch": "hob/engineer/fix", "base_sha": strings.Repeat("a", 40), "expected_head_sha": strings.Repeat("a", 40), "base": "main", "message": "Fix", "title": "Fix", "body": "Details", "files": `[{"path":"file.go","content":"hello"},{"path":"old","delete":true}]`}
			if !GitHubWriteTool(name) {
				t.Fatal("write bypasses approval")
			}
			req, ok := errors.AsType[*ConfirmationRequest](e.checkGitHubWrite(t.Context(), claims, name, args))
			if !ok {
				t.Fatal("missing confirmation")
			}
			for key, value := range args {
				if !strings.Contains(req.Summary, value) {
					t.Fatalf("field %s not shown in full: %s", key, req.Summary)
				}
				changed := maps.Clone(args)
				changed[key] += "changed"
				ctx := WithTurnApproval(t.Context(), req.Action, req.Resource)
				if err := e.checkGitHubWrite(ctx, claims, name, changed); !errors.Is(err, ErrRequireConfirm) {
					t.Fatalf("changed %s reused approval: %v", key, err)
				}
				oversized := maps.Clone(args)
				oversized[key] = strings.Repeat("x", githubApprovalPreviewBytes+1)
				if err := e.checkGitHubWrite(t.Context(), claims, name, oversized); err == nil || errors.Is(err, ErrRequireConfirm) {
					t.Fatalf("oversized %s not refused: %v", key, err)
				}
			}
			ctx := WithTurnApproval(t.Context(), req.Action, req.Resource)
			if err := e.checkGitHubWrite(ctx, claims, name, args); err != nil {
				t.Fatal(err)
			}
			if err := e.checkGitHubWrite(ctx, claims, name, args); !errors.Is(err, ErrRequireConfirm) {
				t.Fatal("approval reused")
			}
		})
	}
}

func TestGitHubApprovalPreview(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ tool, label string }{
		{"github_comment", "comment on"}, {"github_review", "review"}, {"github_merge", "merge"},
		{"github_create_branch", "create a branch in"}, {"github_commit", "commit changes to"}, {"github_open_pull_request", "open a pull request in"},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			args := map[string]string{"owner": "Alice", "repo": "Repo", "number": "863", "body": "Exact text.\n\nNext line.", "event": "REQUEST_CHANGES"}
			e, _ := gatedExecutor(t)
			req, ok := errors.AsType[*ConfirmationRequest](e.checkGitHubWrite(t.Context(), &types.Claims{UserID: "alice"}, tc.tool, args))
			if !ok || req.Preview == nil {
				t.Fatalf("missing preview: %v", req)
			}
			p := req.Preview
			if p.Label != tc.label || p.Target != "alice/repo #863" || p.Body != args["body"] || len(p.Fields) != 1 || p.Fields[0].Label != "Review event" || p.Fields[0].Value != args["event"] {
				t.Fatalf("preview = %v", p)
			}
			if strings.Contains(req.Summary, "sha256:") || strings.Contains(req.Summary, "body:") || strings.Contains(req.Summary, "github_") {
				t.Fatalf("unreadable summary: %s", req.Summary)
			}
			wire := responseToProto(&turn.Response{NeedsConfirmation: true, ConfirmationPreview: p})
			restored := responseFromProto(wire)
			if restored.ConfirmationPreview.GetBody() != args["body"] {
				t.Fatalf("preview lost in transport: %v", restored)
			}
		})
	}
}
