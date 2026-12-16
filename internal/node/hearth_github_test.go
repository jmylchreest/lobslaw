package node

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/audit"
	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/github"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestHobGitHubTurnUsesOwnerCredential(t *testing.T) {
	for _, tool := range []string{"github_pull_request", "github_pull_requests"} {
		t.Run(tool, func(t *testing.T) {
			testHobGitHubTurnUsesOwnerCredential(t, tool)
		})
	}
}

func testHobGitHubTurnUsesOwnerCredential(t *testing.T, tool string) {
	t.Parallel()
	n, executor, requests := newHobGitHubFixture(t)
	var err error
	arguments := `{"owner":"acme","repo":"repo","number":7}`
	wantRequests := int32(2)
	if tool == "github_pull_requests" {
		arguments = `{"owner":"acme","repo":"repo"}`
		wantRequests = 1
	}
	for _, owner := range []string{"alice", "bob"} {
		t.Run(owner, func(t *testing.T) {
			provider := compute.NewMockProvider(compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "pr", Name: tool, Arguments: arguments}}}, compute.MockResponse{Content: "Review finished."})
			n.agent, err = compute.NewAgent(compute.AgentConfig{Provider: provider, Registry: n.toolRegistry, Executor: executor, Bots: botResolverOrNil(n.botSvc)})
			if err != nil {
				t.Fatal(err)
			}
			bot := owner + "-reviewer"
			response, err := n.agent.Run(t.Context(), turn.Request{BotID: bot, Principal: identity.Bot(bot), Claims: &types.Claims{UserID: owner}, Channel: "bot", ChannelID: bot, Message: "Review https://github.com/acme/repo/pull/7"})
			if err != nil || response.NeedsConfirmation || len(response.ToolCalls) != 1 || provider.CallCount() != 2 {
				t.Fatalf("hob turn: %+v %v", response, err)
			}
			var output string
			for _, message := range provider.Calls()[1].Messages {
				if message.Role == "tool" {
					output += message.Content
				}
			}
			if strings.Contains(output, "alice-access") {
				t.Fatal("token reached the model")
			}
			if owner == "alice" {
				if !strings.Contains(output, "Owner's PR") || (tool == "github_pull_request" && !strings.Contains(output, "main.go")) || (tool == "github_pull_requests" && !strings.Contains(output, `"sha":"abc"`)) || requests.Load() != wantRequests {
					t.Fatalf("owner PR unavailable: %s requests=%d", output, requests.Load())
				}
			} else if !strings.Contains(output, "connect with /github connect") || strings.Contains(output, "Owner's PR") || requests.Load() != wantRequests {
				t.Fatalf("unconnected owner used another credential: %s requests=%d", output, requests.Load())
			}
			account, err := n.githubAccount()(t.Context(), &types.Claims{UserID: owner}, "status")
			if err != nil || account.(github.Status).Connected != (owner == "alice") {
				t.Fatalf("account owner status: %v %v", account, err)
			}
			botContext := turn.WithIdentity(t.Context(), turn.Identity{BotID: bot, Principal: identity.Bot(bot), BotOwner: identity.User(owner)})
			if _, err := n.githubAccount()(botContext, &types.Claims{UserID: owner}, "connect"); err == nil {
				t.Fatal("hob started account setup")
			}
		})
	}
	if got := n.toolCatalogueOrNil().List(); len(got) != len(tools.GitHubToolDefs()) {
		raw, _ := json.Marshal(got)
		t.Fatalf("Hob tool picker missing GitHub tools: %s", raw)
	}
}

// newHobGitHubFixture wires two hobs, Alice's stored GitHub credential and a fake GitHub.
func newHobGitHubFixture(t *testing.T) (*Node, *compute.Executor, *atomic.Int32) {
	t.Helper()
	return newHobGitHubWriteFixture(t, false)
}

func newHobGitHubWriteFixture(t *testing.T, writes bool, handlers ...http.HandlerFunc) (*Node, *compute.Executor, *atomic.Int32) {
	t.Helper()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.OpenStore(filepath.Join(t.TempDir(), "state.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	activateTeamFixture(t, store)
	n := &Node{store: store, botSvc: memory.NewBotService(nil, store), toolRegistry: tools.NewRegistry(), builtinsRegistry: tools.NewBuiltins()}
	n.credentialSvc, err = memory.NewCredentialService(nil, store, key)
	if err != nil {
		t.Fatal(err)
	}
	// Seed encrypted fixture records without a running cluster.
	seed := func(bucket, id string, record proto.Message) {
		t.Helper()
		raw, err := proto.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Put(bucket, id, raw); err != nil {
			t.Fatal(err)
		}
	}
	for _, owner := range []string{"alice", "bob"} {
		seed(memory.BucketBots, owner+"-reviewer", &pb.BotRecord{Id: owner + "-reviewer", Owner: "user:" + owner, Enabled: true, Tools: tools.GitHubRoleTools("Reviewer")})
	}
	access, err := crypto.Seal(key, []byte("alice-access"))
	if err != nil {
		t.Fatal(err)
	}
	refresh, err := crypto.Seal(key, []byte("alice-refresh"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("user:alice"))
	subject := hex.EncodeToString(sum[:])
	connectionData, _ := json.Marshal(github.Status{Connected: true, Login: "alice-gh", WriteAccess: writes})
	data, err := crypto.Seal(key, connectionData)
	if err != nil {
		t.Fatal(err)
	}
	seed(memory.BucketCredentials, "github:"+subject, &pb.CredentialRecord{Id: "alice-credential", Provider: "github", Subject: subject, Owner: "user:alice", Connector: "github", AccessToken: access, RefreshToken: refresh, ConnectorData: data, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour)), Scopes: []string{"github:read"}, AllowedSkills: []string{"github"}, AllowedScopesPerSkill: map[string]*pb.AllowedScopes{"github": {Scopes: []string{"github:read"}}}})
	var requests atomic.Int32
	fake := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "Bearer alice-access" || (!writes && r.Method != http.MethodGet) {
			t.Error("PR read did not use its owner's read credential")
		}
		w.Header().Set("Content-Type", "application/json")
		if len(handlers) > 0 {
			handlers[0](w, r)
			return
		}
		switch r.URL.Path {
		case "/repos/acme/repo/issues/7/comments", "/repos/acme/repo/pulls/7/reviews":
			if r.Method != http.MethodPost {
				t.Error("expected write")
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":643,"user":{"login":"alice-gh"}}`))
		case "/repos/acme/repo/pulls":
			_, _ = w.Write([]byte(`[{"number":7,"title":"Owner's PR","head":{"sha":"abc"}}]`))
		case "/repos/acme/repo/pulls/7":
			_, _ = w.Write([]byte(`{"number":7,"title":"Owner's PR","changed_files":1}`))
		case "/repos/acme/repo/pulls/7/files":
			_, _ = w.Write([]byte(`[{"filename":"main.go","status":"modified"}]`))
		default:
			t.Errorf("unexpected GitHub request %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	sink, err := audit.NewLocalSink(audit.LocalConfig{Path: filepath.Join(t.TempDir(), "audit.jsonl")})
	if err != nil {
		t.Fatal(err)
	}
	n.auditLog, err = audit.NewAuditLog(t.Context(), audit.Config{Sinks: []audit.AuditSink{sink}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := n.auditLog.Close(); err != nil {
			t.Error(err)
		}
	})
	n.githubSvc, err = github.New(github.Config{
		ClientID:         "Iv1.test",
		APIBaseURL:       "https://api.github.com",
		Include:          []string{"acme/repo"},
		Client:           fake.Client(),
		Credentials:      n.credentialSvc.ForConnector("github"),
		Audit:            n.auditLog.Append,
		RepositoryAccess: n.githubRepositoryAccess,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.githubSvc.Close(context.Background()) })
	if err := tools.RegisterGitHubBuiltins(n.builtinsRegistry, n.githubSvc); err != nil {
		t.Fatal(err)
	}
	for _, def := range tools.GitHubToolDefs() {
		if err := n.toolRegistry.Register(def); err != nil {
			t.Fatal(err)
		}
	}
	n.policyEngine = policy.NewEngine(store, nil)
	n.policyEngine.SetDefaults([]types.PolicyRule{{ID: "read", Subject: "*", Action: "tool:exec", Resource: "github_*", Effect: types.EffectAllow}, {ID: "setup", Subject: "*", Action: "command:exec", Resource: "github", Effect: types.EffectAllow}})
	executor := compute.NewExecutor(n.toolRegistry, n.policyEngine, nil, compute.ExecutorConfig{}, nil)
	executor.SetBuiltins(n.builtinsRegistry)
	return n, executor, &requests
}

func TestHobGitHubCommentRequiresApprovalAndAudits(t *testing.T) {
	n, executor, requests := newHobGitHubWriteFixture(t, true)
	provider := compute.NewMockProvider(compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "read", Name: "github_pull_request", Arguments: `{"owner":"acme","repo":"repo","number":7}`}}}, compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "write", Name: "github_comment", Arguments: `{"owner":"acme","repo":"repo","number":7,"body":"Reviewed"}`}}}, compute.MockResponse{Content: "Posted"})
	agent, err := compute.NewAgent(compute.AgentConfig{Provider: provider, Registry: n.toolRegistry, Executor: executor, Bots: botResolverOrNil(n.botSvc)})
	if err != nil {
		t.Fatal(err)
	}
	req := turn.Request{BotID: "alice-reviewer", Principal: identity.Bot("alice-reviewer"), Claims: &types.Claims{UserID: "alice"}, Channel: "bot", ChannelID: "alice-reviewer", Message: "Review and comment"}
	response, err := agent.Run(t.Context(), req)
	if err != nil || !response.NeedsConfirmation || requests.Load() != 2 {
		t.Fatalf("before approval response=%+v calls=%d err=%v", response, requests.Load(), err)
	}
	if len(response.Messages) == 0 {
		t.Fatal("missing resumable approval")
	}
	response, err = agent.Resume(compute.WithTurnApproval(t.Context(), response.ConfirmationAction, response.ConfirmationResource), req, response.Messages)
	if err != nil || response.NeedsConfirmation || requests.Load() != 3 {
		t.Fatalf("after approval response=%+v calls=%d err=%v", response, requests.Load(), err)
	}
	entries, err := n.auditLog.Query(t.Context(), "local", types.AuditFilter{Action: "github:comment"})
	if err != nil || len(entries) != 2 {
		t.Fatalf("audit %+v %v", entries, err)
	}
	for _, entry := range entries {
		if entry.ActorScope != "bot:alice-reviewer" || entry.Target != "acme/repo#7" {
			t.Fatalf("wrong audit caller %+v", entry)
		}
	}
	found := false
	for _, entry := range entries {
		if entry.ResultHash == "643" {
			found = true
		}
	}
	if !found {
		t.Fatal("missing resulting id")
	}
	var output string
	for _, call := range provider.Calls() {
		for _, message := range call.Messages {
			if message.Role == "tool" {
				output += message.Content
			}
		}
	}
	if !strings.Contains(output, "alice-gh") || strings.Contains(output, "alice-access") {
		t.Fatalf("write identity/token output %s", output)
	}
}

func TestHobGitHubExactGrantAfterUntrustedRead(t *testing.T) {
	n, executor, requests := newHobGitHubWriteFixture(t, true)
	n.policyEngine.SetDefaults([]types.PolicyRule{
		{ID: "tool", Subject: "*", Action: "tool:exec", Resource: "github_*", Effect: types.EffectAllow},
		{ID: "comment", Subject: "user:bot:alice-reviewer", Action: "github:comment", Resource: "acme/repo", Effect: types.EffectAllow},
	})
	provider := compute.NewMockProvider(compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "read", Name: "github_pull_request", Arguments: `{"owner":"acme","repo":"repo","number":7}`}}}, compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "write", Name: "github_comment", Arguments: `{"owner":"acme","repo":"repo","number":7,"body":"Reviewed"}`}}}, compute.MockResponse{Content: "Posted"})
	agent, err := compute.NewAgent(compute.AgentConfig{Provider: provider, Registry: n.toolRegistry, Executor: executor, Bots: botResolverOrNil(n.botSvc)})
	if err != nil {
		t.Fatal(err)
	}
	response, err := agent.Run(t.Context(), turn.Request{BotID: "alice-reviewer", Principal: identity.Bot("alice-reviewer"), Claims: &types.Claims{UserID: "alice"}, Channel: "bot", ChannelID: "alice-reviewer", Message: "Review and comment"})
	if err != nil || response.NeedsConfirmation || requests.Load() != 3 {
		t.Fatalf("exact exception response=%+v calls=%d err=%v", response, requests.Load(), err)
	}
}

func TestHobGitHubRefusesOutOfRoleAndRepository(t *testing.T) {
	t.Run("reviewer cannot invoke merge", func(t *testing.T) {
		n, executor, requests := newHobGitHubWriteFixture(t, true)
		provider := compute.NewMockProvider(compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "merge", Name: "github_merge", Arguments: `{"owner":"acme","repo":"repo","number":7,"expected_head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","decision":"merge"}`}}}, compute.MockResponse{Content: "Refused"})
		agent, err := compute.NewAgent(compute.AgentConfig{Provider: provider, Registry: n.toolRegistry, Executor: executor, Bots: botResolverOrNil(n.botSvc)})
		if err != nil {
			t.Fatal(err)
		}
		response, err := agent.Run(t.Context(), turn.Request{BotID: "alice-reviewer", Principal: identity.Bot("alice-reviewer"), Claims: &types.Claims{UserID: "alice"}, Message: "Merge"})
		if err != nil || response.NeedsConfirmation || requests.Load() != 0 || len(response.ToolCalls) != 1 || !strings.Contains(response.ToolCalls[0].Error, "bot tool restrictions") {
			t.Fatalf("out of role %+v calls=%d %v", response, requests.Load(), err)
		}
		for _, tool := range provider.Calls()[0].Tools {
			if tool.Name == "github_merge" {
				t.Fatal("reviewer model offered merge")
			}
		}
	})
	t.Run("repository policy excludes reads and writes", func(t *testing.T) {
		n, _, requests := newHobGitHubWriteFixture(t, true)
		n.policyEngine.SetDefaults([]types.PolicyRule{{ID: "exclude", Subject: "user:bot:alice-reviewer", Action: "github:repository", Resource: "acme/repo", Effect: types.EffectDeny}})
		ctx := turn.WithIdentity(t.Context(), turn.Identity{Principal: identity.Bot("alice-reviewer"), BotID: "alice-reviewer", BotOwner: identity.User("alice"), UserID: "alice"})
		if _, err := n.githubSvc.PullRequests(ctx, "acme", "repo", ""); err == nil || !strings.Contains(err.Error(), "scope") {
			t.Fatalf("read scope %v", err)
		}
		if _, err := n.githubSvc.PullRequestTimeline(ctx, "acme", "repo", 7); err == nil || !strings.Contains(err.Error(), "scope") {
			t.Fatalf("timeline scope %v", err)
		}
		if _, err := n.githubSvc.Comment(ctx, "acme", "repo", 7, "comment"); err == nil || !strings.Contains(err.Error(), "scope") {
			t.Fatalf("write scope %v", err)
		}
		if requests.Load() != 0 {
			t.Fatal("out of scope contacted GitHub")
		}
	})
}
