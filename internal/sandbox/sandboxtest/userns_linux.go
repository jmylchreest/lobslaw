//go:build linux

// Package sandboxtest holds helpers shared by the tests of packages that
// run real sandboxed children.
package sandboxtest

import (
	"os/exec"
	"sync"
	"testing"
)

var capableUserNS = sync.OnceValue(func() bool {
	unshare, err := exec.LookPath("unshare")
	if err != nil {
		return false
	}
	return exec.Command(unshare, "--user", "--map-root-user", "--net", "true").Run() == nil
})

// RequireCapableUserNS skips the test where a new user namespace grants no
// capabilities, so its network namespace and nft rules cannot be set up.
func RequireCapableUserNS(t testing.TB) {
	t.Helper()
	if !capableUserNS() {
		t.Skip("user namespaces grant no capabilities here (AppArmor restrict_unprivileged_userns, a container seccomp profile, or no unshare)")
	}
}
