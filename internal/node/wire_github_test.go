package node

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestWireGitHub(t *testing.T) {
	n := &Node{}
	b := tools.NewBuiltins()
	if err := n.wireGitHub(b); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.Get("github_repos"); ok {
		t.Fatal("disabled connector registered")
	}
	n.cfg.Security.GitHub.Enabled = true
	n.cfg.Security.GitHub.ClientID = "Iv1.test"
	if _, err := n.registerAgentTools(b, nil); err == nil {
		t.Fatal("compute-only node accepted enabled connector")
	}
	if err := n.wireGitHub(b); err == nil {
		t.Fatal("missing local services accepted")
	}
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.OpenStore(filepath.Join(t.TempDir(), "state.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	n.credentialSvc, err = memory.NewCredentialService(nil, store, key)
	if err != nil {
		t.Fatal(err)
	}
	n.policyEngine = policy.NewEngine(store, nil)
	n.toolRegistry = tools.NewRegistry()
	if err := n.wireGitHub(b); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.githubSvc.Close(context.Background()) })
	for _, def := range tools.GitHubToolDefs() {
		if _, ok := b.Get(def.Name); !ok {
			t.Fatal("missing builtin")
		}
	}
	management := n.githubManagement()
	if _, err := management(t.Context(), nil, "status", nil); err == nil {
		t.Fatal("anonymous management accepted")
	}
	claims := &types.Claims{UserID: "alice", Roles: []string{"reader"}}
	if _, err := management(t.Context(), claims, "status", nil); err == nil {
		t.Fatal("management bypassed policy")
	}
	n.policyEngine.SetDefaults([]types.PolicyRule{{ID: "github", Subject: "role:reader", Action: "command:exec", Resource: "github", Effect: types.EffectAllow}})
	if message, err := management(t.Context(), claims, "status", nil); err != nil || message != "GitHub is not connected. Connect with /github connect." {
		t.Fatalf("status: %s %v", message, err)
	}
}
