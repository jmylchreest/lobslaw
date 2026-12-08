//go:build linux

package node

import (
	"testing"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
	"github.com/jmylchreest/lobslaw/internal/sandbox/sandboxtest"
)

// The boot probe builds a private root rather than trusting the
// user-namespace sysctls: it agrees with unshare(1) making a mount
// namespace with private propagation, on hosts that allow it and on
// those whose seccomp profile or LSM refuses it.
func TestPrivateRootProbeMatchesTheHost(t *testing.T) {
	if got, want := probeSandbox().PrivateRootSupported, sandboxtest.MountNamespacesWork(); got != want {
		t.Errorf("PrivateRootSupported = %v, but a mount namespace here works = %v", got, want)
	}
	if !sandbox.Probe().UserNamespacesSupported && probeSandbox().PrivateRootSupported {
		t.Error("a private root reported where user namespaces are off")
	}
}
