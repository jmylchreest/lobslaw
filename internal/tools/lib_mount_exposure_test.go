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
