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
	if got := n.toolCatalogueOrNil().List(); len(got) != 5 {
		raw, _ := json.Marshal(got)
		t.Fatalf("Hob tool picker missing GitHub tools: %s", raw)
	}
}

// newHobGitHubFixture wires two hobs, Alice's stored GitHub credential and a fake GitHub.
func newHobGitHubFixture(t *testing.T) (*Node, *compute.Executor, *atomic.Int32) {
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
		seed(memory.BucketBots, owner+"-reviewer", &pb.BotRecord{Id: owner + "-reviewer", Owner: "user:" + owner, Enabled: true, Tools: []string{"github_pull_request", "github_pull_requests"}})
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
	data, err := crypto.Seal(key, []byte(`{"connected":true,"login":"alice-gh"}`))
	if err != nil {
		t.Fatal(err)
	}
	seed(memory.BucketCredentials, "github:"+subject, &pb.CredentialRecord{Id: "alice-credential", Provider: "github", Subject: subject, Owner: "user:alice", Connector: "github", AccessToken: access, RefreshToken: refresh, ConnectorData: data, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour)), Scopes: []string{"github:read"}, AllowedSkills: []string{"github"}, AllowedScopesPerSkill: map[string]*pb.AllowedScopes{"github": {Scopes: []string{"github:read"}}}})
	var requests atomic.Int32
	fake := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "Bearer alice-access" || r.Method != http.MethodGet {
			t.Error("PR read did not use its owner's read credential")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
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
	n.githubSvc, err = github.New(github.Config{
		ClientID:    "Iv1.test",
		APIBaseURL:  "https://api.github.com",
		Include:     []string{"acme/repo"},
		Client:      fake.Client(),
		Credentials: n.credentialSvc.ForConnector("github"),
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
