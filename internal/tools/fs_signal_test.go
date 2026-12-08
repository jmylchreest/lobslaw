package tools

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/sandbox"
)

// The in-process fs builtins never go through Apply, so the hardline
// floor guards the Signal data directory for them. A reloaded policy.d
// file only narrows what the floor and the mounts allow: even one that
// grants the directory outright, beside a storage mount that covers it,
// cannot point read_file at the keys. Not parallel: the mount resolver,
// the path guard and the floor are process-wide.
func TestFsBuiltinsCannotBePointedAtTheSignalKeys(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(root, "signal")
	if err := os.Mkdir(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	keys := filepath.Join(dataDir, "identity")
	other := filepath.Join(root, "notes.md")
	for _, f := range []string{keys, other} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mounts := NewMountResolver()
	mounts.Register("work", root, MountMode{Read: true, Write: true}, nil)
	prevMounts := activeMountResolver.Load()
	SetActiveMountResolver(mounts)
	t.Cleanup(func() { activeMountResolver.Store(prevMounts) })
	guardRegistryWith(t, "read_file", &sandbox.Policy{
		Mounts: []sandbox.PolicyMount{{Path: dataDir, Read: true, Write: true}, {Path: root, Read: true}},
	})

	if _, payload, exit := guardPath("read_file", other, MountMode{Read: true}); exit != 0 {
		t.Fatalf("a file beside the keys refused, so the test proves nothing: %s", payload)
	}
	release, err := policy.ProtectDir("signal-keys", "the Signal channel's keys", dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, _, exit := guardPath("read_file", keys, MountMode{Read: true}); exit == 0 {
		t.Fatal("read_file reached the Signal keys through a policy granting them")
	}
}
