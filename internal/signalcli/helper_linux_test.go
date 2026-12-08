//go:build linux

package signalcli

import (
	"os"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
)

// The fake signal-cli is sandboxed, so Apply reexecs this binary as the
// helper and the relay, as the node's own binary is.
func init() {
	sandbox.RunHelper(os.Args[1:], nil)
}
