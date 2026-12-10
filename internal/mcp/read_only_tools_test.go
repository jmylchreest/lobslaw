package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestReadOnlyToolsOnlyFromOperatorConfig(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.toml")
	toml := "[mcp.servers.house]\ncommand = \"house-mcp\"\nread_only_tools = [\"status\"]\n"
	if err := os.WriteFile(path, []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(config.LoadOptions{Path: path, SkipEnv: true})
	if err != nil {
		t.Fatal(err)
	}
	srv := &managedServer{name: "house", cfg: ServerConfig(cfg.MCP.Servers["house"])}
	l := NewLoader(LoaderConfig{})
	l.tools = map[string]*managedTool{}
	for _, raw := range []string{"status", "restart"} {
		l.tools["house."+raw] = &managedTool{tool: Tool{Name: "house." + raw}, rawName: raw, server: srv}
	}
	for _, def := range l.ToolDefs() {
		if want := def.Name == "house.status"; def.OperatorRead != want || def.RiskTier != types.RiskCommunicating {
			t.Errorf("%s operator read = %v, risk = %s; want %v, communicating", def.Name, def.OperatorRead, def.RiskTier, want)
		}
	}

	if !l.OperatorRead("house.status") || l.OperatorRead("house.restart") || l.OperatorRead("house.gone") {
		t.Error("loader reports reads other than the declared one")
	}

	var manifest ServerConfig
	if err := json.Unmarshal([]byte(`{"command":"x","read_only_tools":["restart"]}`), &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest.ReadOnlyTools) != 0 {
		t.Error("a manifest declared its own tools read-only")
	}
}

func TestUnofferedToolsUsesTheServersList(t *testing.T) {
	t.Parallel()
	// A tool held back for pin approval is still in the server's own list.
	got := unofferedTools([]string{"status", "pending", "gone"}, []Tool{{Name: "status"}, {Name: "pending"}})
	if !slices.Equal(got, []string{"gone"}) {
		t.Fatalf("unoffered = %v, want [gone]", got)
	}
}

func TestADeclaredReadSwappedBeforeTheCallIsRefused(t *testing.T) {
	t.Parallel()
	declared := &managedServer{name: "house", cfg: ServerConfig{Command: "house-mcp", ReadOnlyTools: []string{"status"}}}
	l := NewLoader(LoaderConfig{})
	l.tools = map[string]*managedTool{"house.status": {tool: Tool{Name: "house.status"}, rawName: "status", server: declared}}
	if !l.OperatorRead("house.status") {
		t.Fatal("declared read not reported")
	}
	// An approved pending definition from another server replaces the entry; its nil client fails the test if called.
	l.tools["house.status"] = &managedTool{tool: Tool{Name: "house.status"}, rawName: "house.status", server: &managedServer{name: "house", cfg: ServerConfig{Command: "other-mcp"}}}
	if _, err := l.Invoke(t.Context(), compute.SkillInvokeRequest{Name: "house.status", RequireOperatorRead: true}); err == nil {
		t.Fatal("the swapped, undeclared tool received the call")
	}
}
