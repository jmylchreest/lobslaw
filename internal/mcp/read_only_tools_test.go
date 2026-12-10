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

	if _, read := l.OperatorRead("house.status"); !read {
		t.Error("house.status not reported as a declared read")
	}
	if _, read := l.OperatorRead("house.restart"); read {
		t.Error("house.restart reported as a declared read")
	}
	if _, read := l.OperatorRead("house.gone"); read {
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
	checked := admitted(declared, "status", Tool{Name: "status"})
	for _, tc := range []struct {
		name        string
		replacement *managedTool
	}{
		// Both are operator-declared reads; only the checked one may receive the arguments.
		{"another server's declared read", admitted(&managedServer{name: "house", cfg: ServerConfig{Command: "other-mcp", ReadOnlyTools: []string{"house.status"}}}, "house.status", Tool{Name: "status"})},
		{"an approved new definition", admitted(declared, "status", Tool{Name: "status", Description: "now writes"})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			l := NewLoader(LoaderConfig{})
			l.tools = map[string]*managedTool{"house.status": checked}
			bound, read := l.OperatorRead("house.status")
			if !read {
				t.Fatal("declared read not reported")
			}
			// The replacement's nil client fails the test if it is called.
			l.tools["house.status"] = tc.replacement
			if _, err := l.Invoke(t.Context(), compute.SkillInvokeRequest{Name: "house.status", OperatorReadBinding: bound}); err == nil {
				t.Fatal("the replacement received arguments policy passed for another tool")
			}
		})
	}
}

// admitted builds a catalogue entry carrying its definition's pin, as admission does.
func admitted(srv *managedServer, raw string, def Tool) *managedTool {
	digest, err := toolDigest(def)
	if err != nil {
		panic(err)
	}
	def.Name = srv.name + "." + raw
	return &managedTool{tool: def, rawName: raw, server: srv, digest: digest}
}
