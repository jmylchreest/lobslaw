package tools

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseMountMode(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in            string
		want          MountMode
		wantErr       bool
		wantCanonical string
	}{
		{"", MountMode{Read: true}, false, "r"},
		{"r", MountMode{Read: true}, false, "r"},
		{"ro", MountMode{Read: true}, false, "r"},
		{"rw", MountMode{Read: true, Write: true}, false, "rw"},
		{"RW", MountMode{Read: true, Write: true}, false, "rw"},
		{"rx", MountMode{Read: true, Exec: true}, false, "rx"},
		{"rwx", MountMode{Read: true, Write: true, Exec: true}, false, "rwx"},
		{"wx", MountMode{Read: true, Write: true, Exec: true}, false, "rwx"},
		{"q", MountMode{}, true, ""},
	}
	for _, tc := range cases {
		got, err := ParseMountMode(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseMountMode(%q) want error, got %+v", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseMountMode(%q) error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseMountMode(%q) = %+v, want %+v", tc.in, got, tc.want)
		}
		if got.String() != tc.wantCanonical {
			t.Errorf("ParseMountMode(%q).String() = %q, want %q", tc.in, got.String(), tc.wantCanonical)
		}
	}
}

func TestMountResolverRejectsAbsolutePathOutsideAnyMount(t *testing.T) {
	t.Parallel()
	r := NewMountResolver()
	r.Register("workspace", "/home/u/ws", MountMode{Read: true, Write: true}, nil)
	_, err := r.Resolve("/etc/passwd", MountMode{Read: true})
	if !errors.Is(err, ErrOutsideMounts) {
		t.Errorf("err=%v; want ErrOutsideMounts", err)
	}
}

func TestMountResolverAcceptsAbsolutePathInsideMount(t *testing.T) {
	t.Parallel()
	r := NewMountResolver()
	r.Register("workspace", "/home/u/ws", MountMode{Read: true, Write: true}, nil)
	got, err := r.Resolve("/home/u/ws/notes.md", MountMode{Read: true})
	if err != nil {
		t.Fatal(err)
	}
	if got != "/home/u/ws/notes.md" {
		t.Errorf("resolved: %q", got)
	}
}

func TestMountResolverAbsolutePathPicksLongestRoot(t *testing.T) {
	t.Parallel()
	r := NewMountResolver()
	r.Register("home", "/home", MountMode{Read: true}, nil)
	r.Register("ws", "/home/u/ws", MountMode{Read: true, Write: true}, nil)
	if _, err := r.Resolve("/home/u/ws/x.md", MountMode{Read: true, Write: true}); err != nil {
		t.Fatalf("write under ws should succeed: %v", err)
	}
	if _, err := r.Resolve("/home/other/x.md", MountMode{Read: true, Write: true}); !errors.Is(err, ErrModeDenied) {
		t.Errorf("write under home should be denied (mode r): %v", err)
	}
}

func TestMountResolverAbsolutePathSiblingNotPrefix(t *testing.T) {
	t.Parallel()
	r := NewMountResolver()
	r.Register("foo", "/srv/foo", MountMode{Read: true}, nil)
	if _, err := r.Resolve("/srv/foobar/x", MountMode{Read: true}); !errors.Is(err, ErrOutsideMounts) {
		t.Errorf("err=%v; want ErrOutsideMounts (sibling, not prefix)", err)
	}
}

func TestMountResolverRejectsUnknownLabel(t *testing.T) {
	t.Parallel()
	r := NewMountResolver()
	_, err := r.Resolve("workspace/foo.md", MountMode{Read: true})
	if !errors.Is(err, ErrMountNotFound) {
		t.Errorf("err=%v; want ErrMountNotFound", err)
	}
}

func TestMountResolverResolvesSubpath(t *testing.T) {
	t.Parallel()
	r := NewMountResolver()
	r.Register("workspace", "/home/u/ws", MountMode{Read: true, Write: true}, nil)
	got, err := r.Resolve("workspace/notes.md", MountMode{Read: true})
	if err != nil {
		t.Fatal(err)
	}
	if got != "/home/u/ws/notes.md" {
		t.Errorf("resolved: %q", got)
	}
}

func TestMountResolverRejectsTraversal(t *testing.T) {
	t.Parallel()
	r := NewMountResolver()
	r.Register("workspace", "/home/u/ws", MountMode{Read: true, Write: true}, nil)
	_, err := r.Resolve("workspace/../../../etc/passwd", MountMode{Read: true})
	if !errors.Is(err, ErrPathEscape) {
		t.Errorf("err=%v; want ErrPathEscape", err)
	}
}

func TestMountResolverEnforcesReadOnly(t *testing.T) {
	t.Parallel()
	r := NewMountResolver()
	r.Register("snaps", "/data/snap", MountMode{Read: true}, nil)
	_, err := r.Resolve("snaps/a.db", MountMode{Read: true, Write: true})
	if !errors.Is(err, ErrModeDenied) {
		t.Errorf("err=%v; want ErrModeDenied", err)
	}
	got, err := r.Resolve("snaps/a.db", MountMode{Read: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, "/data/snap/") {
		t.Errorf("read should succeed: %q", got)
	}
}

func TestMountResolverEnforcesExec(t *testing.T) {
	t.Parallel()
	r := NewMountResolver()
	r.Register("bin", "/lobslaw/bin", MountMode{Read: true, Exec: true}, nil)
	if _, err := r.Resolve("bin/foo", MountMode{Read: true, Exec: true}); err != nil {
		t.Fatalf("exec should succeed: %v", err)
	}
	if _, err := r.Resolve("bin/foo", MountMode{Read: true, Write: true}); !errors.Is(err, ErrModeDenied) {
		t.Errorf("write on rx mount should be denied: %v", err)
	}
}

func TestMountResolverAppliesExcludes(t *testing.T) {
	t.Parallel()
	r := NewMountResolver()
	r.Register("workspace", "/home/u/ws", MountMode{Read: true, Write: true}, []string{"secret.*"})
	_, err := r.Resolve("workspace/secret.key", MountMode{Read: true})
	if !errors.Is(err, ErrExcluded) {
		t.Errorf("err=%v; want ErrExcluded", err)
	}
}

func TestMountResolverLabelsSorted(t *testing.T) {
	t.Parallel()
	r := NewMountResolver()
	r.Register("charlie", "/c", MountMode{Read: true}, nil)
	r.Register("alpha", "/a", MountMode{Read: true}, nil)
	r.Register("bravo", "/b", MountMode{Read: true}, nil)
	labels := r.Labels()
	if strings.Join(labels, ",") != "alpha,bravo,charlie" {
		t.Errorf("labels order: %v", labels)
	}
}

func TestMountResolverMountsSnapshot(t *testing.T) {
	t.Parallel()
	r := NewMountResolver()
	r.Register("ws", "/ws", MountMode{Read: true, Write: true}, []string{"*.tmp"})
	r.Register("bin", "/bin", MountMode{Read: true, Exec: true}, nil)
	got := r.Mounts()
	if len(got) != 2 {
		t.Fatalf("Mounts() len = %d; want 2", len(got))
	}
	if got[0].Label != "bin" || got[1].Label != "ws" {
		t.Errorf("expected sorted labels, got %v", got)
	}
	if got[1].Mode.String() != "rw" || len(got[1].Excludes) != 1 {
		t.Errorf("ws mount snapshot wrong: %+v", got[1])
	}
}

// #437: read_file, write_file and edit_file refuse a symlink that leads out of the mount, and follow one that stays inside.
func TestFileToolsStayInsideTheMountThroughSymlinks(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "real.txt"), []byte("inside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.txt", filepath.Join(root, "alias.txt")); err != nil {
		t.Fatal(err)
	}
	withMounts(t, map[string]string{"workspace": root})
	ctx := t.Context()

	escapes := []struct {
		name string
		run  func() ([]byte, int, error)
	}{
		{"read by label", func() ([]byte, int, error) {
			return readFileBuiltin(ctx, map[string]string{"path": "workspace/link/secret.txt"})
		}},
		{"read by absolute path", func() ([]byte, int, error) {
			return readFileBuiltin(ctx, map[string]string{"path": filepath.Join(root, "link", "secret.txt")})
		}},
		{"write", func() ([]byte, int, error) {
			return writeFileBuiltin(ctx, map[string]string{"path": "workspace/link/planted.txt", "content": "x"})
		}},
		{"edit", func() ([]byte, int, error) {
			return editFileBuiltin(ctx, map[string]string{"path": "workspace/link/secret.txt", "old_string": "SECRET", "new_string": "CHANGED"})
		}},
	}
	for _, tc := range escapes {
		out, _, err := tc.run()
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if !strings.Contains(string(out), "path_escape") || strings.Contains(string(out), "SECRET") {
			t.Errorf("%s through a symlink out of the mount = %s; want a path_escape refusal", tc.name, out)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "planted.txt")); !os.IsNotExist(err) {
		t.Error("write_file created a file outside the mount")
	}
	if got, _ := os.ReadFile(filepath.Join(outside, "secret.txt")); string(got) != "SECRET" {
		t.Errorf("edit_file changed a file outside the mount: %q", got)
	}

	if out, _, err := readFileBuiltin(ctx, map[string]string{"path": "workspace/alias.txt"}); err != nil || !strings.Contains(string(out), "inside") {
		t.Fatalf("a symlink inside the mount stopped working: %s, %v", out, err)
	}
	if _, _, err := writeFileBuiltin(ctx, map[string]string{"path": "workspace/alias.txt", "content": "updated"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "real.txt")); string(got) != "updated" {
		t.Errorf("write through an inside symlink = %q; want updated", got)
	}
}

// #509 review: the mount root is anchored at first use, so re-pointing a symlink in the root path is not followed.
func TestMountRootHandleIsAnchoredAtFirstUse(t *testing.T) {
	base, other := t.TempDir(), t.TempDir()
	for dir, body := range map[string]string{base: "original", other: "swapped"} {
		if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(t.TempDir(), "mount")
	if err := os.Symlink(base, link); err != nil {
		t.Fatal(err)
	}
	withMounts(t, map[string]string{"workspace": link})
	read := func() string {
		out, _, err := readFileBuiltin(t.Context(), map[string]string{"path": "workspace/note.txt"})
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	if !strings.Contains(read(), "original") {
		t.Fatal("first read did not reach the mount")
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	if got := read(); strings.Contains(got, "swapped") || !strings.Contains(got, "original") {
		t.Fatalf("read after re-pointing the root symlink = %s; want the anchored directory", got)
	}
}

// #509 review: overlapping mounts open through the mount that authorised the path, not the deepest one.
func TestOverlappingMountsOpenThroughTheAuthorisingMount(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "shared.txt"), []byte("in A, outside B"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../shared.txt", filepath.Join(sub, "link.txt")); err != nil {
		t.Fatal(err)
	}
	withMounts(t, map[string]string{"a": root, "b": sub})
	out, _, err := readFileBuiltin(t.Context(), map[string]string{"path": "a/sub/link.txt"})
	if err != nil || !strings.Contains(string(out), "in A, outside B") {
		t.Fatalf("a path authorised by mount a was opened under mount b: %s, %v", out, err)
	}
	if out, _, _ := readFileBuiltin(t.Context(), map[string]string{"path": "b/link.txt"}); !strings.Contains(string(out), "path_escape") {
		t.Fatalf("the same link through mount b = %s; want path_escape", out)
	}
}

// os.Root refuses absolute symlinks even when they point inside the mount; the docs say so.
func TestAbsoluteSymlinkInsideTheMountIsRefused(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "real.txt"), []byte("inside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "real.txt"), filepath.Join(root, "abs.txt")); err != nil {
		t.Fatal(err)
	}
	withMounts(t, map[string]string{"workspace": root})
	if out, _, _ := readFileBuiltin(t.Context(), map[string]string{"path": "workspace/abs.txt"}); !strings.Contains(string(out), "path_escape") {
		t.Fatalf("absolute symlink = %s; want path_escape", out)
	}
}

// #509 review: remote_scp reports a local symlink out of the mount as path_escape in both directions.
func TestRemoteSCPLocalEscapeIsPathEscape(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	withMounts(t, map[string]string{"workspace": root})
	if out, _, err := remoteUpload(t.Context(), nil, "workspace/link/secret.txt", "/tmp/x"); err != nil || !strings.Contains(string(out), "path_escape") {
		t.Fatalf("upload through the link = %s, %v; want path_escape", out, err)
	}
	target, payload, exit := resolveFsTarget("workspace/link/planted.txt", true)
	if exit != 0 {
		t.Fatalf("resolve: %s", payload)
	}
	if out, _, err := writeDownload(target, []byte("x")); err != nil || !strings.Contains(string(out), "path_escape") {
		t.Fatalf("download through the link = %s, %v; want path_escape", out, err)
	}
	if _, err := os.Stat(filepath.Join(outside, "planted.txt")); !os.IsNotExist(err) {
		t.Fatal("download wrote outside the mount")
	}
}

// A target resolved before its mount is replaced keeps the old mount's handle open (review on #509).
func TestReplacingAMountKeepsResolvedTargetsUsable(t *testing.T) {
	oldRoot, newRoot := t.TempDir(), t.TempDir()
	r := NewMountResolver()
	r.Register("workspace", oldRoot, MountMode{Read: true, Write: true}, nil)
	target, err := r.ResolveTarget("workspace/a.txt", MountMode{Write: true})
	if err != nil {
		t.Fatal(err)
	}
	r.Register("workspace", newRoot, MountMode{Read: true}, nil)
	if err := target.WriteFile([]byte("x"), 0o600); err != nil {
		t.Fatalf("write through a target resolved before the replacement: %v", err)
	}
	if _, err := os.Stat(filepath.Join(oldRoot, "a.txt")); err != nil {
		t.Fatalf("write did not land in the mount that authorised it: %v", err)
	}
	if _, err := r.ResolveTarget("workspace/a.txt", MountMode{Write: true}); !errors.Is(err, ErrModeDenied) {
		t.Fatalf("new resolve after replacement = %v, want ErrModeDenied from the read-only mount", err)
	}
}

// Review on #509: the root is pinned at registration, so re-pointing it before the first file access is not followed.
func TestMountRootIsAnchoredAtRegistration(t *testing.T) {
	base, other := t.TempDir(), t.TempDir()
	for dir, body := range map[string]string{base: "original", other: "swapped"} {
		if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(t.TempDir(), "mount")
	if err := os.Symlink(base, link); err != nil {
		t.Fatal(err)
	}
	withMounts(t, map[string]string{"workspace": link})
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	out, _, err := readFileBuiltin(t.Context(), map[string]string{"path": "workspace/note.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(out); strings.Contains(got, "swapped") || !strings.Contains(got, "original") {
		t.Fatalf("first read after re-pointing the root = %s; want the directory registered", got)
	}
}

// A root that cannot be opened at registration fails closed, even if it appears later.
func TestMountRootUnopenableAtRegistrationFailsClosed(t *testing.T) {
	root := filepath.Join(t.TempDir(), "later")
	r := NewMountResolver()
	r.Register("workspace", root, MountMode{Read: true, Write: true}, nil)
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ResolveTarget("workspace/a.txt", MountMode{Write: true}); err == nil || !strings.Contains(err.Error(), "could not be opened at registration") {
		t.Fatalf("resolve on a root missing at registration = %v; want a fail-closed error", err)
	}
	r.Register("workspace", root, MountMode{Read: true, Write: true}, nil)
	if _, err := r.ResolveTarget("workspace/a.txt", MountMode{Write: true}); err != nil {
		t.Fatalf("re-registering did not retry the open: %v", err)
	}
}

// list_files lists through the mount handle too, so a symlinked directory cannot list names outside the mount.
func TestListFilesStaysInsideTheMount(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	for _, dir := range []string{outside, filepath.Join(root, "real")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "name.txt"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(root, "out")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real", filepath.Join(root, "in")); err != nil {
		t.Fatal(err)
	}
	withMounts(t, map[string]string{"workspace": root})
	out, _, err := listFilesBuiltin(t.Context(), map[string]string{"path": "workspace/out"})
	if err != nil || !strings.Contains(string(out), "path_escape") {
		t.Fatalf("listing a symlink out of the mount = %s, %v; want path_escape", out, err)
	}
	out, _, err = listFilesBuiltin(t.Context(), map[string]string{"path": "workspace/in"})
	if err != nil || !strings.Contains(string(out), "name.txt") {
		t.Fatalf("listing a symlink inside the mount = %s, %v; want its entries", out, err)
	}
}
