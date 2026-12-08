//go:build linux

// Package sandboxtest holds helpers shared by the tests of packages that
// run real sandboxed children.
package sandboxtest

import (
	"os/exec"
	"sync"
	"testing"
)

func unshareWorks(args ...string) bool {
	unshare, err := exec.LookPath("unshare")
	if err != nil {
		return false
	}
	return exec.Command(unshare, append(args, "true")...).Run() == nil
}

var (
	capableUserNS = sync.OnceValue(func() bool { return unshareWorks("--user", "--map-root-user", "--net") })
	anyUserNS     = sync.OnceValue(func() bool { return unshareWorks("--user") })
	processNS     = sync.OnceValue(func() bool {
		return unshareWorks("--user", "--map-root-user", "--pid", "--fork", "--ipc", "--uts")
	})
	mountNS = sync.OnceValue(func() bool { return unshareWorks("--user", "--map-root-user", "--mount") })
)

// RequireMountNS skips the test where a new user namespace can't add the
// mount namespace a private root is built in.
func RequireMountNS(t testing.TB) {
	t.Helper()
	if !mountNS() {
		t.Skip("a new user namespace can't add a mount namespace here (AppArmor restrict_unprivileged_userns, a container seccomp profile, or no unshare)")
	}
}

// MountNamespacesWork says whether a new user namespace can add a mount
// namespace with private propagation, as unshare(1) makes by default.
func MountNamespacesWork() bool { return mountNS() }

// ProcessNamespacesWork says whether a new user namespace grants its first
// process the capabilities to add the PID, IPC and UTS namespaces a
// non-isolated stdio server runs in. It asks for no network namespace.
func ProcessNamespacesWork() bool { return processNS() }

// RequireCapableUserNS skips the test where a new user namespace grants no
// capabilities, so its network namespace and nft rules cannot be set up.
func RequireCapableUserNS(t testing.TB) {
	t.Helper()
	if !capableUserNS() {
		t.Skip("user namespaces grant no capabilities here (AppArmor restrict_unprivileged_userns, a container seccomp profile, or no unshare)")
	}
}

// RequireUserNS skips the test where a user namespace can't be created at
// all, but keeps it where one is created without capabilities.
func RequireUserNS(t testing.TB) {
	t.Helper()
	if !anyUserNS() {
		t.Skip("user namespaces can't be created here (a container seccomp profile, a sysctl, or no unshare)")
	}
}
