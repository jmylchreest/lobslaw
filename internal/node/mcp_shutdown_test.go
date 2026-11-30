package node

import (
	"context"
	"log/slog"
	"testing"

	"google.golang.org/grpc"

	"github.com/jmylchreest/lobslaw/internal/mcp"
	"github.com/jmylchreest/lobslaw/internal/tools"
)

func TestShutdownClosesMCPLoader(t *testing.T) {
	loader := mcp.NewLoader(mcp.LoaderConfig{})
	defer func() { _ = loader.Close() }()
	script := `read -r init
printf '{"id":1,"result":{"serverInfo":{"name":"fixture"}}}\n'
read -r list
printf '{"id":2,"result":{"tools":[]}}\n'
cat >/dev/null`
	if err := loader.AddServer(t.Context(), "fixture", tools.MCPServerSpec{Command: "sh", Args: []string{"-c", script}}); err != nil {
		t.Fatal(err)
	}
	n := &Node{server: grpc.NewServer(), shutdownOnce: make(chan struct{}), log: slog.Default(), mcpLoader: loader}
	if err := n.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := len(loader.ListServers()); got != 0 {
		t.Fatalf("%d MCP servers remain after shutdown", got)
	}
}
