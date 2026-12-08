package signalcli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrepareDataDirCreatesItPrivate(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "state", "signal")
	if err := PrepareDataDir(dir, nil); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != dataDirMode {
		t.Fatalf("created with mode %#o, want %#o", perm, dataDirMode)
	}
	// An existing private directory is accepted as it is.
	if err := PrepareDataDir(dir, nil); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareDataDirRefusesAnExposedDirectory(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	wide := filepath.Join(root, "wide")
	if err := os.Mkdir(wide, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(wide, 0o750); err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(root, "private")
	if err := os.Mkdir(private, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(private, link); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	mount := filepath.Join(root, "workspace")
	cases := map[string]struct {
		dir       string
		forbidden []string
	}{
		"relative":               {"signal", nil},
		"group readable":         {wide, nil},
		"symlink":                {link, nil},
		"not a directory":        {file, nil},
		"inside a mount":         {filepath.Join(mount, "signal"), []string{mount}},
		"is a mount":             {mount, []string{mount}},
		"contains a mount":       {root, []string{filepath.Join(root, "x", "mount")}},
		"inside via a link":      {filepath.Join(private, "keys"), []string{link}},
		"inside a missing mount": {filepath.Join(root, "later", "signal"), []string{filepath.Join(root, "later")}},
	}
	for name, tc := range cases {
		if err := PrepareDataDir(tc.dir, tc.forbidden); err == nil {
			t.Errorf("%s: accepted %s", name, tc.dir)
		}
	}
}

func TestPrepareDataDirAcceptsASiblingOfAGrant(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	// "workspace-signal" shares a prefix with "workspace" but is not inside it.
	if err := PrepareDataDir(filepath.Join(root, "workspace-signal"), []string{filepath.Join(root, "workspace")}); err != nil {
		t.Fatal(err)
	}
}
