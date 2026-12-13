package node

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/github"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func seedGitHubRole(t *testing.T, n *Node, role string) string {
	t.Helper()
	bot := "alice-" + strings.ToLower(role)
	raw, err := proto.Marshal(&pb.BotRecord{Id: bot, Owner: "user:alice", Enabled: true, Tools: tools.GitHubRoleTools(role)})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.store.Put(memory.BucketBots, bot, raw); err != nil {
		t.Fatal(err)
	}
	return bot
}

func hobEngineerHandler(t *testing.T, head *atomic.Value, writes *atomic.Int32) http.HandlerFunc {
	t.Helper()
	baseSHA, newSHA := strings.Repeat("a", 40), strings.Repeat("b", 40)
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			switch {
			case r.URL.Path == "/repos/acme/repo":
				_, _ = w.Write([]byte(`{"default_branch":"main"}`))
			case strings.Contains(r.URL.Path, "/branches/"):
				_, _ = w.Write([]byte(`{"protected":false,"commit":{"sha":"` + head.Load().(string) + `"}}`))
			case strings.Contains(r.URL.Path, "/git/commits/"):
				_, _ = w.Write([]byte(`{"tree":{"sha":"` + baseSHA + `"}}`))
			default:
				t.Errorf("unexpected read %s", r.URL.Path)
			}
			return
		}
		writes.Add(1)
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/git/refs"):
			if body["ref"] != "refs/heads/hob/alice-engineer/fix" || body["sha"] != baseSHA {
				t.Errorf("branch %+v", body)
			}
			_, _ = w.Write([]byte(`{"object":{"sha":"` + baseSHA + `"}}`))
		case strings.Contains(r.URL.Path, "/git/refs/heads/"):
			if body["force"] != false || body["sha"] != newSHA {
				t.Errorf("unsafe push %+v", body)
			}
			head.Store(newSHA)
			_, _ = w.Write([]byte(`{"object":{"sha":"` + newSHA + `"}}`))
		case strings.HasSuffix(r.URL.Path, "/pulls"):
			if body["head"] != "hob/alice-engineer/fix" || head.Load().(string) != newSHA {
				t.Errorf("wrong PR head %+v", body)
			}
			_, _ = w.Write([]byte(`{"id":643,"number":7,"html_url":"https://github.com/acme/repo/pull/7"}`))
		default:
			_, _ = w.Write([]byte(`{"sha":"` + newSHA + `"}`))
		}
	}
}

func TestHobGitHubEngineerRequiresApprovalAndAudits(t *testing.T) {
	baseSHA, newSHA := strings.Repeat("a", 40), strings.Repeat("b", 40)
	var head atomic.Value
	head.Store(baseSHA)
	var writes atomic.Int32
	n, executor, requests := newHobGitHubWriteFixture(t, true, hobEngineerHandler(t, &head, &writes))
	bot := seedGitHubRole(t, n, "Engineer")
	responses := []compute.MockResponse{
		{ToolCalls: []compute.ToolCall{{ID: "branch", Name: "github_create_branch", Arguments: `{"owner":"acme","repo":"repo","branch":"fix","base_sha":"` + baseSHA + `"}`}}},
		{ToolCalls: []compute.ToolCall{{ID: "commit", Name: "github_commit", Arguments: `{"owner":"acme","repo":"repo","branch":"hob/alice-engineer/fix","expected_head_sha":"` + baseSHA + `","message":"Fix","files":[{"path":"file.go","content":"hello"}]}`}}},
		{ToolCalls: []compute.ToolCall{{ID: "pr", Name: "github_open_pull_request", Arguments: `{"owner":"acme","repo":"repo","branch":"hob/alice-engineer/fix","base":"main","expected_head_sha":"` + newSHA + `","title":"Fix","body":"Details"}`}}},
		{Content: "Opened"},
	}
	provider := compute.NewMockProvider(responses...)
	agent, err := compute.NewAgent(compute.AgentConfig{Provider: provider, Registry: n.toolRegistry, Executor: executor, Bots: botResolverOrNil(n.botSvc)})
	if err != nil {
		t.Fatal(err)
	}
	req := turn.Request{BotID: bot, Principal: identity.Bot(bot), Claims: &types.Claims{UserID: "alice"}, Channel: "bot", ChannelID: bot, Message: "Create a branch, commit and open a PR"}
	response, err := agent.Run(t.Context(), req)
	if err != nil || !response.NeedsConfirmation || requests.Load() != 0 {
		t.Fatalf("before approval %+v %v requests=%d", response, err, requests.Load())
	}
	for i, wantWrites := range []int32{1, 5, 6} {
		if !response.NeedsConfirmation {
			t.Fatalf("step %d bypassed approval", i)
		}
		if i == 1 && (!strings.Contains(response.ConfirmationReason, "hello") || !strings.Contains(response.ConfirmationReason, "file.go")) {
			t.Fatal("files not previewed")
		}
		response, err = agent.Resume(compute.WithTurnApproval(t.Context(), response.ConfirmationAction, response.ConfirmationResource), req, response.Messages)
		if err != nil || writes.Load() != wantWrites {
			t.Fatalf("step %d %+v %v writes=%d", i, response, err, writes.Load())
		}
	}
	if response.NeedsConfirmation {
		t.Fatal("flow did not finish")
	}
	for action, want := range map[string]int{"create_branch": 2, "commit": 8, "open_pull_request": 2} {
		entries, err := n.auditLog.Query(t.Context(), "local", types.AuditFilter{Action: "github:" + action})
		if err != nil || len(entries) != want {
			t.Fatalf("%s audit %+v %v", action, entries, err)
		}
		for _, entry := range entries {
			if entry.ActorScope != "bot:alice-engineer" || !strings.HasPrefix(entry.Target, "acme/repo") || len(entry.Argv) == 0 || entry.Argv[0] != "hob/alice-engineer/fix" {
				t.Errorf("audit %+v", entry)
			}
		}
	}
	var output string
	for _, call := range provider.Calls() {
		for _, message := range call.Messages {
			if message.Role == "tool" {
				output += message.Content
			}
		}
	}
	if !strings.Contains(output, newSHA) || !strings.Contains(output, "https://github.com/acme/repo/pull/7") || strings.Contains(output, "alice-access") {
		t.Fatalf("results %s", output)
	}
}

func TestHobGitHubEngineerOutOfRoleAndExcluded(t *testing.T) {
	for _, role := range []string{"Reviewer", "Maintainer"} {
		for _, name := range []string{"github_create_branch", "github_commit", "github_open_pull_request"} {
			t.Run(role+" "+name, func(t *testing.T) {
				n, executor, requests := newHobGitHubWriteFixture(t, true)
				bot := seedGitHubRole(t, n, role)
				provider := compute.NewMockProvider(compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "write", Name: name, Arguments: `{"owner":"acme","repo":"repo"}`}}}, compute.MockResponse{Content: "Refused"})
				agent, err := compute.NewAgent(compute.AgentConfig{Provider: provider, Registry: n.toolRegistry, Executor: executor, Bots: botResolverOrNil(n.botSvc)})
				if err != nil {
					t.Fatal(err)
				}
				response, err := agent.Run(t.Context(), turn.Request{BotID: bot, Principal: identity.Bot(bot), Claims: &types.Claims{UserID: "alice"}, Message: "Write"})
				if err != nil || response.NeedsConfirmation || requests.Load() != 0 || len(response.ToolCalls) != 1 || !strings.Contains(response.ToolCalls[0].Error, "bot tool restrictions") {
					t.Fatalf("out of role %+v %v", response, err)
				}
				for _, tool := range provider.Calls()[0].Tools {
					if tool.Name == "github_create_branch" || tool.Name == "github_commit" || tool.Name == "github_open_pull_request" {
						t.Fatal("engineer tool advertised")
					}
				}
			})
		}
	}
	t.Run("excluded repository", func(t *testing.T) {
		n, _, requests := newHobGitHubWriteFixture(t, true)
		n.policyEngine.SetDefaults([]types.PolicyRule{{ID: "exclude", Subject: "user:bot:alice-engineer", Action: "github:repository", Resource: "acme/repo", Effect: types.EffectDeny}})
		ctx := turn.WithIdentity(t.Context(), turn.Identity{Principal: identity.Bot("alice-engineer"), BotID: "alice-engineer", BotOwner: identity.User("alice"), UserID: "alice"})
		sha := strings.Repeat("a", 40)
		if _, err := n.githubSvc.CreateBranch(ctx, "acme", "repo", "fix", sha); err == nil {
			t.Fatal("excluded branch accepted")
		}
		if _, err := n.githubSvc.Commit(ctx, "acme", "repo", "hob/alice-engineer/fix", sha, "Fix", []github.CommitFile{{Path: "a", Content: new("x")}}); err == nil {
			t.Fatal("excluded commit accepted")
		}
		if _, err := n.githubSvc.OpenPullRequest(ctx, "acme", "repo", "hob/alice-engineer/fix", "main", sha, "Fix", ""); err == nil {
			t.Fatal("excluded PR accepted")
		}
		if requests.Load() != 0 {
			t.Fatal("excluded repository contacted GitHub")
		}
	})
}

func TestHobGitHubChangedFilesCannotUseApproval(t *testing.T) {
	_, executor, requests := newHobGitHubWriteFixture(t, true)
	ctx := turn.WithIdentity(t.Context(), turn.Identity{Principal: identity.Bot("alice-engineer"), BotID: "alice-engineer", BotOwner: identity.User("alice"), UserID: "alice"})
	args := map[string]string{"owner": "acme", "repo": "repo", "branch": "hob/alice-engineer/fix", "expected_head_sha": strings.Repeat("a", 40), "message": "Fix", "files": `[{"path":"file.go","content":"approved"}]`}
	req := compute.InvokeRequest{ToolName: "github_commit", Claims: &types.Claims{UserID: "alice"}, Params: args}
	_, err := executor.Invoke(ctx, req)
	confirmation, ok := errors.AsType[*compute.ConfirmationRequest](err)
	if !ok || requests.Load() != 0 {
		t.Fatalf("missing approval sent requests: %d %v", requests.Load(), err)
	}
	for _, raw := range []string{`[{"path":"file.go","content":"changed"}]`, `[{"path":"file.go","delete":true}]`, `[{"path":"other.go","content":"approved"}]`} {
		t.Run(raw, func(t *testing.T) {
			changed := req
			changed.Params = maps.Clone(args)
			changed.Params["files"] = raw
			if _, err := executor.Invoke(compute.WithTurnApproval(ctx, confirmation.Action, confirmation.Resource), changed); !errors.Is(err, compute.ErrRequireConfirm) || requests.Load() != 0 {
				t.Fatalf("changed files used approval: requests=%d err=%v", requests.Load(), err)
			}
		})
	}
}
