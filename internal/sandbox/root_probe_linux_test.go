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

// The probe directory is absolute and names the directory made, whatever
// $TMPDIR is. A relative one once reached the child as a relative path,
// which it refuses; one through a symlink and then ".." was cleaned by
// text into a path that did not exist, so the grant was skipped and the
// directory left behind.
func TestRootProbeDirNamesWhatItMade(t *testing.T) {
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "a", "b"), filepath.Join(base, "link")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(base)
	want, err := filepath.EvalSymlinks(filepath.Join(base, "a"))
	if err != nil {
		t.Fatal(err)
	}
	// Concatenated, not joined: filepath.Join would clean "link/.." away.
	for name, tmpdir := range map[string]string{
		"relative":          "a",
		"symlink then ..":   base + "/link/..",
		"relative, symlink": "link/..",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("TMPDIR", tmpdir)
			dir, err := rootProbeDir()
			if err != nil {
				t.Fatal(err)
			}
			if !filepath.IsAbs(dir) {
				t.Fatalf("probe directory %q is relative", dir)
			}
			if st, err := os.Stat(dir); err != nil || !st.IsDir() {
				t.Fatalf("probe directory %q is not the one made: %v", dir, err)
			}
			if filepath.Dir(dir) != want {
				t.Errorf("probe directory %q is not in %s, where %q leads", dir, want, tmpdir)
			}
			if err := os.Remove(dir); err != nil {
				t.Errorf("removing by the returned path: %v", err)
			}
			if len(rootGrants(rootProbePolicy(dir))) != 2 {
				t.Errorf("probe policy from %q gets no private root", dir)
			}
		})
	}
}

// Only a grant of /dev/shm alone gets a tmpfs of the tool's own.
func TestOwnShmOnlyForAGrantOfSharedMemoryAlone(t *testing.T) {
	t.Parallel()
	shm := rootGrant{Path: "/dev/shm", Write: true}
	for name, tc := range map[string]struct {
		grants []rootGrant
		own    bool
	}{
		"alone":                {[]rootGrant{{Path: "/dev/null", Write: true}, shm, {Path: "/usr", Exec: true}}, true},
		"not granted":          {[]rootGrant{{Path: "/dev/null", Write: true}}, false},
		"with a grant inside":  {[]rootGrant{shm, {Path: "/dev/shm/pulse-shm-1"}}, false},
		"under a grant of dev": {[]rootGrant{{Path: "/dev"}, shm}, false},
		"beside a sibling":     {[]rootGrant{shm, {Path: "/dev/shmem"}}, true},
	} {
		if got := ownShm(tc.grants) != nil; got != tc.own {
			t.Errorf("%s: own tmpfs = %v, want %v", name, got, tc.own)
		}
	}
}
