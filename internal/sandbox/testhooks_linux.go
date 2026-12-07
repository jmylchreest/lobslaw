//go:build linux && sandboxtesthooks

package sandbox

import "os"

// Only binaries built with -tags sandboxtesthooks honour this, so a
// production helper can never be talked out of Landlock by its env.
func init() {
	landlockForcedOff = func() bool { return os.Getenv("LOBSLAW_TEST_LANDLOCK_OFF") != "" }
}
