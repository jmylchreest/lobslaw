package signalcli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrepareDataDirCreatesItPrivate(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "state", "signal")
	if _, err := PrepareDataDir(dir, nil); err != nil {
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
	if _, err := PrepareDataDir(dir, nil); err != nil {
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
		"a space":                {filepath.Join(root, "my signal"), nil},
		"an option after a tab":  {filepath.Join(root, "s\t-javaagent:x.jar"), nil},
		"a quote":                {filepath.Join(root, `s"x`), nil},
		"a newline":              {filepath.Join(root, "s\nx"), nil},
	}
	for name, tc := range cases {
		if _, err := PrepareDataDir(tc.dir, tc.forbidden); err == nil {
			t.Errorf("%s: accepted %s", name, tc.dir)
		}
	}
}

func TestPrepareDataDirAcceptsASiblingOfAGrant(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	// "workspace-signal" shares a prefix with "workspace" but is not inside it.
	if _, err := PrepareDataDir(filepath.Join(root, "workspace-signal"), []string{filepath.Join(root, "workspace")}); err != nil {
		t.Fatal(err)
	}
}

// The path in use is the resolved one, so a link above the directory
// cannot move it later without the next check noticing.
func TestPrepareDataDirReturnsTheResolvedPath(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(root, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(root, "via")); err != nil {
		t.Fatal(err)
	}
	got, err := PrepareDataDir(filepath.Join(root, "via", "signal"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(real, "signal"); got != want {
		t.Fatalf("PrepareDataDir = %q, want %q", got, want)
	}
}

// Another user able to write a directory above the data directory could
// rename it away and put their own in its place; the sticky bit stops
// that, as on /tmp.
func TestPrepareDataDirChecksEveryDirectoryAboveIt(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	open := filepath.Join(root, "open")
	if err := os.Mkdir(open, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareDataDir(filepath.Join(open, "state", "signal"), nil); err == nil {
		t.Fatal("accepted a data directory under a directory every user can write")
	}
	sticky := filepath.Join(root, "sticky")
	if err := os.Mkdir(sticky, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sticky, 0o777|os.ModeSticky); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareDataDir(filepath.Join(sticky, "signal"), nil); err != nil {
		t.Fatalf("refused a data directory under a sticky directory: %v", err)
	}
}

// The resolved path is what reaches JAVA_TOOL_OPTIONS, so a link above
// the data directory leading to a path with a space is refused too.
func TestPrepareDataDirChecksTheResolvedPathsCharacters(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	spaced := filepath.Join(root, "a -javaagent:x")
	if err := os.Mkdir(spaced, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(spaced, link); err != nil {
		t.Fatal(err)
	}
	if got, err := PrepareDataDir(filepath.Join(link, "signal"), nil); err == nil {
		t.Fatalf("accepted %q, which would split JAVA_TOOL_OPTIONS", got)
	}
}
