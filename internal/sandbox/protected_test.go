package sandbox

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// protectedTree is a data directory protected from any grant and an
// install directory protected from write grants, both registered until
// the test ends. Not parallel: protections are process-wide.
func protectedTree(t *testing.T) (root, keys, install string, holder *Protection) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	keys = filepath.Join(root, "lib", "signal")
	install = filepath.Join(root, "opt", "signal-cli")
	for _, d := range []string{keys, install} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	holder, err = Protect("the test channel", []string{keys}, []string{install})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(holder.Release)
	return root, keys, install, holder
}

func TestCheckProtectedRefusesEveryGrantOverAProtectedPath(t *testing.T) {
	root, keys, install, holder := protectedTree(t)
	if err := os.Symlink(filepath.Join(root, "lib"), filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	refused := map[string]*Policy{
		"a read mount of a parent":  {Mounts: []PolicyMount{{Path: filepath.Join(root, "lib"), Read: true}}},
		"a mount inside":            {Mounts: []PolicyMount{{Path: filepath.Join(keys, "data"), Read: true}}},
		"the path itself, exec":     {Mounts: []PolicyMount{{Path: keys, Exec: true}}},
		"a parent through a link":   {Mounts: []PolicyMount{{Path: filepath.Join(root, "alias"), Read: true}}},
		"a missing path inside":     {Mounts: []PolicyMount{{Path: filepath.Join(keys, "later", "x"), Read: true, Write: true}}},
		"an allowed path":           {AllowedPaths: []string{root}},
		"a read-only allowed path":  {AllowedPaths: []string{keys}, ReadOnlyPaths: []string{keys}},
		"write to the install root": {Mounts: []PolicyMount{{Path: install, Read: true, Write: true}}},
		"write to a parent of it":   {Mounts: []PolicyMount{{Path: filepath.Join(root, "opt"), Write: true}}},
		"write inside it":           {AllowedPaths: []string{filepath.Join(install, "lib")}},
		"everything":                {Mounts: []PolicyMount{{Path: "/", Read: true}}},
	}
	for name, p := range refused {
		if err := CheckProtected(p); !errors.Is(err, ErrProtected) {
			t.Errorf("%s: err = %v, want it refused", name, err)
		}
	}
	allowed := map[string]*Policy{
		"read and exec of the install root": {Mounts: []PolicyMount{{Path: install, Read: true, Exec: true}}},
		"a sibling sharing a prefix":        {Mounts: []PolicyMount{{Path: keys + "-other", Read: true, Write: true}}},
		"an unrelated tree":                 {Mounts: []PolicyMount{{Path: filepath.Join(root, "work"), Read: true, Write: true}}},
		"the holder's own grant":            {Mounts: []PolicyMount{{Path: keys, Read: true, Write: true}}, Holder: holder},
	}
	for name, p := range allowed {
		if err := CheckProtected(p); err != nil {
			t.Errorf("%s: refused: %v", name, err)
		}
	}
	holder.Release()
	if err := CheckProtected(refused["an allowed path"]); err != nil {
		t.Errorf("still refused after release: %v", err)
	}
}

// Apply is where every spawner meets the sandbox, so it refuses before
// anything starts, on any platform.
func TestApplyRefusesAProtectedGrant(t *testing.T) {
	root, _, _, _ := protectedTree(t)
	cmd := exec.Command("/bin/true")
	_, err := Apply(cmd, &Policy{NoNewPrivs: true, Mounts: []PolicyMount{{Path: root, Read: true}}})
	if !errors.Is(err, ErrProtected) {
		t.Fatalf("Apply = %v, want the grant refused", err)
	}
}

// A policy.d file that grants a protected path is rejected at load, and
// on every hot reload, with the reason, rather than loaded and then
// refused at each use.
func TestLoaderRejectsAPolicyOverAProtectedPath(t *testing.T) {
	root, keys, _, _ := protectedTree(t)
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("shell_command.toml", "paths = [\""+filepath.Dir(keys)+":r\"]\n")
	write("other.toml", "paths = [\""+filepath.Join(root, "work")+":rw\"]\n")
	res, err := LoadPolicyDirs([]string{dir}, LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Policies["shell_command"] != nil {
		t.Fatal("a policy granting the protected directory's parent was loaded")
	}
	if res.Policies["other"] == nil {
		t.Fatalf("an unrelated policy was not loaded: %v", res.Errors)
	}
	found := false
	for _, err := range res.Errors {
		found = found || errors.Is(err, ErrProtected)
	}
	if !found {
		t.Fatalf("rejection not reported: %v", res.Errors)
	}
}
