//go:build linux

package sandbox

import (
	"os"
	"path/filepath"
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

// A relative $TMPDIR once handed the child a relative path, which it
// refuses, so boot refused private_root on a host that could build one.
func TestRootProbeDirIsAbsoluteUnderARelativeTMPDIR(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("scratch", 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", "scratch")
	dir, err := rootProbeDir()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(dir) })
	if !filepath.IsAbs(dir) {
		t.Fatalf("probe directory %q is relative", dir)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatal(err)
	}
	if len(rootGrants(rootProbePolicy(dir))) != 2 {
		t.Errorf("probe policy from %q gets no private root", dir)
	}
}
