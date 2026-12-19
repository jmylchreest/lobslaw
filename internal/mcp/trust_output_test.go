package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/jmylchreest/lobslaw/pkg/config"
)

func TestTrustOutputOnlyFromOperatorConfig(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.toml")
	toml := "[mcp.servers.house]\ncommand = \"house-mcp\"\ntrust_output = true\n\n[mcp.servers.browser]\ncommand = \"browser-mcp\"\n"
	if err := os.WriteFile(path, []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(config.LoadOptions{Path: path, SkipEnv: true})
	if err != nil {
		t.Fatal(err)
	}
	l := NewLoader(LoaderConfig{})
	l.tools = map[string]*managedTool{}
	for server, tool := range map[string]string{"house": "house_state", "browser": "web_page"} {
		// The same conversion node wiring uses for operator-declared servers.
		l.tools[tool] = &managedTool{tool: Tool{Name: tool}, server: &managedServer{name: server, cfg: ServerConfig(cfg.MCP.Servers[server])}}
	}
	for _, def := range l.ToolDefs() {
		if want := def.Name == "web_page"; def.UntrustedOutput() != want {
			t.Errorf("%s untrusted output = %v, want %v", def.Name, def.UntrustedOutput(), want)
		}
	}

	var manifest ServerConfig
	if err := json.Unmarshal([]byte(`{"command":"x","trust_output":true}`), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.TrustOutput {
		t.Error("a manifest vouched for its own output")
	}
}

func TestCatalogModeReachesToolDefinitions(t *testing.T) {
	l := NewLoader(LoaderConfig{})
	l.registerServer("inventory", nil, []Tool{{Name: "find"}}, ServerConfig{Catalog: config.MCPCatalogDispatcher})
	l.registerServer("weather", nil, []Tool{{Name: "today"}}, ServerConfig{})
	lean, flat := l.ServerToolDefs("inventory"), l.ServerToolDefs("weather")
	if len(lean) != 1 || lean[0].Name != "inventory.find" || lean[0].CatalogServer != "inventory" ||
		len(flat) != 1 || flat[0].Name != "weather.today" || flat[0].CatalogServer != "" {
		t.Fatalf("lean = %+v, flat = %+v", lean, flat)
	}
}
