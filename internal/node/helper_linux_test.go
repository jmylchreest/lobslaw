//go:build linux

package node

import (
	"os"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
)

// Stdio MCP servers started by these tests are sandboxed, so Apply
// reexecs this binary as the helper, as the node's own binary is.
func init() {
	sandbox.RunHelper(os.Args[1:], nil)
}
