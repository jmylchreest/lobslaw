package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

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
		want := types.RiskCommunicating
		if def.Name == "house.status" {
			want = types.RiskReversible
		}
		if def.RiskTier != want {
			t.Errorf("%s risk = %s, want %s", def.Name, def.RiskTier, want)
		}
	}

	var manifest ServerConfig
	if err := json.Unmarshal([]byte(`{"command":"x","read_only_tools":["restart"]}`), &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest.ReadOnlyTools) != 0 {
		t.Error("a manifest declared its own tools read-only")
	}
}
