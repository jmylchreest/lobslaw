//go:build linux

package sandbox

import (
	"testing"
)

// The probe's policy never depends on where lobslaw is installed: a
// binary at /lobslaw once made it grant /, which gets no private root,
// so boot refused private_root on a host that could build one.
func TestRootProbePolicyAlwaysWantsARoot(t *testing.T) {
	t.Parallel()
	got := rootGrants(rootProbePolicy(t.TempDir()))
	if len(got) != 2 {
		t.Fatalf("probe grants = %+v, want /dev/null and its own directory", got)
	}
	for _, g := range got {
		if g.Path == "/" {
			t.Errorf("probe grants / itself: %+v", got)
		}
	}
	if rootGrants(rootProbePolicy("/")) != nil {
		t.Error("a policy granting / should get no private root, which is why the probe must not grant it")
	}
}
