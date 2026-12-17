package tools

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUntrustedMountRealPaths(t *testing.T) {
	root := t.TempDir()
	external := filepath.Join(root, "external")
	if err := os.Mkdir(external, 0o700); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(external, "note.txt")
	if err := os.WriteFile(note, []byte("external"), 0o600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(external, alias); err != nil {
		t.Fatal(err)
	}
	resolver := NewMountResolver()
	resolver.SetUntrustedRoots([]string{external})
	// Adding another runtime label cannot change the operator's declaration.
	resolver.Register("runtime", external, MountMode{Read: true}, nil)
	for _, tc := range []struct {
		name, path      string
		recursive, want bool
	}{
		{name: "real file", path: note, want: true},
		{name: "symlink", path: filepath.Join(alias, "note.txt"), want: true},
		{name: "parent traversal", path: external + "/../external/note.txt", want: true},
		{name: "sibling prefix", path: root, want: false},
		{name: "recursive parent", path: root, recursive: true, want: true},
		{name: "unresolved path", path: filepath.Join(root, "absent"), want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, _ := resolver.pathExposure(tc.path, tc.recursive); got != tc.want {
				t.Errorf("exposure=%v want %v", got, tc.want)
			}
		})
	}
	resolver.SetUntrustedRoots([]string{"/"})
	if exposed, _ := resolver.pathExposure(note, false); !exposed {
		t.Fatal("untrusted filesystem root did not expose file")
	}
	resolver.SetUntrustedRoots(nil)
	if exposed, _ := resolver.pathExposure(note, false); exposed {
		t.Fatal("operator could not remove the declaration")
	}
}

func TestInboundRootsExposeOnlyInsideTheDirectory(t *testing.T) {
	root := t.TempDir()
	incoming := filepath.Join(root, "incoming")
	resolver := NewMountResolver()
	resolver.SetInboundRoots([]string{incoming})
	workspace := filepath.Join(root, "notes.txt")
	if err := os.WriteFile(workspace, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if exposed, _ := resolver.pathExposure(workspace, false); exposed {
		t.Fatal("ordinary file exposed while the incoming directory is missing")
	}
	if exposed, _ := resolver.pathExposure(filepath.Join(root, "absent"), false); exposed {
		t.Fatal("unresolved path exposed by a missing incoming directory")
	}
	if err := os.MkdirAll(filepath.Join(incoming, "turn1"), 0o700); err != nil {
		t.Fatal(err)
	}
	upload := filepath.Join(incoming, "turn1", "a.txt")
	if err := os.WriteFile(upload, []byte("attached"), 0o600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(incoming, alias); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, path      string
		recursive, want bool
	}{
		{name: "attachment", path: upload, want: true},
		{name: "attachment via symlink", path: filepath.Join(alias, "turn1", "a.txt"), want: true},
		{name: "incoming listing", path: incoming, want: true},
		{name: "workspace file", path: workspace, want: false},
		{name: "recursive parent", path: root, recursive: true, want: true},
		{name: "sibling prefix", path: root, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, _ := resolver.pathExposure(tc.path, tc.recursive); got != tc.want {
				t.Errorf("exposure=%v want %v", got, tc.want)
			}
		})
	}
}

func TestInboundRootRelativePathIsResolved(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.MkdirAll(filepath.Join("incoming", "turn1"), 0o700); err != nil {
		t.Fatal(err)
	}
	upload := filepath.Join(dir, "incoming", "turn1", "a.txt")
	if err := os.WriteFile(upload, []byte("attached"), 0o600); err != nil {
		t.Fatal(err)
	}
	resolver := NewMountResolver()
	resolver.SetInboundRoots([]string{"incoming"})
	if exposed, _ := resolver.pathExposure(upload, false); !exposed {
		t.Fatal("relative incoming dir did not expose an absolute attachment path")
	}
}
