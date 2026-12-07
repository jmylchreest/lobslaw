//go:build linux && sandboxtesthooks

package sandbox

import (
	"os"
	"strconv"
)

// Only binaries built with -tags sandboxtesthooks honour this, so a
// production helper can never be talked out of Landlock by its env.
func init() {
	landlockForcedOff = func() bool { return os.Getenv("LOBSLAW_TEST_LANDLOCK_OFF") != "" }
	// Stands in for an older kernel: caps the ABI the helper acts on.
	kernelABI := landlockKernelABI
	landlockKernelABI = func() int {
		if n, err := strconv.Atoi(os.Getenv("LOBSLAW_TEST_LANDLOCK_ABI")); err == nil {
			return min(n, kernelABI())
		}
		return kernelABI()
	}
}
