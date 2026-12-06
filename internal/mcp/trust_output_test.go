package mcp

import (
	"encoding/json"
	"testing"
)

func TestTrustOutputOnlyFromOperatorConfig(t *testing.T) {
	t.Parallel()
	l := NewLoader(LoaderConfig{})
	l.tools = map[string]*managedTool{
		"house_state": {tool: Tool{Name: "house_state"}, server: &managedServer{name: "house", cfg: ServerConfig{TrustOutput: true}}},
		"web_page":    {tool: Tool{Name: "web_page"}, server: &managedServer{name: "browser"}},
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
