package policy

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFloorProtectsARegisteredDirectory(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	root := filepath.Join(base, "signal")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(base, "alias")); err != nil {
		t.Fatal(err)
	}
	release, err := ProtectDir("signal-keys", "these are the Signal channel's keys", root)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]PathVerdict{
		root:                                       PathDenied,
		filepath.Join(root, "data", "+44.d"):       PathDenied,
		filepath.Join(base, "alias", "data"):       PathDenied,
		filepath.Join(root, "..", "signal", "x"):   PathDenied,
		root + "-other":                            PathAllowed,
		filepath.Join(base, "unrelated", "signal"): PathAllowed,
	} {
		if got, err := CheckPath(path); got != want {
			t.Errorf("CheckPath(%q) = %v, %v; want %v", path, got, err, want)
		}
	}
	if err := CheckCommandPaths("cat " + filepath.Join(root, "data", "accounts.json")); !IsHardline(err) {
		t.Errorf("a shell command naming the directory was not refused: %v", err)
	}
	release()
	if got, err := CheckPath(filepath.Join(root, "data")); got != PathAllowed {
		t.Errorf("still refused after release: %v", err)
	}
}
