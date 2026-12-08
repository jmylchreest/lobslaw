package signalcli

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// dataDirMode is the only mode the data directory may have: it holds
// the linked device's identity keys in plaintext.
const dataDirMode fs.FileMode = 0o700

// PrepareDataDir creates dir 0700 when missing and checks an existing one.
// It refuses a directory that is not absolute, is a symlink, is not owned
// by this process's user, has any group or other permission bit, or lies
// inside one of forbidden: the paths tools are granted. Each forbidden
// path is compared after resolving symlinks, so a link cannot smuggle the
// data directory into a grant.
func PrepareDataDir(dir string, forbidden []string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("signal data directory %q must be absolute", dir)
	}
	dir = filepath.Clean(dir)
	if err := os.MkdirAll(dir, dataDirMode); err != nil {
		return fmt.Errorf("signal data directory: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("signal data directory: %w", err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("signal data directory %q is a symlink; name the directory itself", dir)
	}
	if !info.IsDir() {
		return fmt.Errorf("signal data directory %q is not a directory", dir)
	}
	if perm := info.Mode().Perm(); perm&^dataDirMode != 0 {
		return fmt.Errorf("signal data directory %q has mode %#o; it holds identity keys and must be %#o (chmod 700 it)", dir, perm, dataDirMode)
	}
	if err := checkOwner(dir, info); err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fmt.Errorf("signal data directory: %w", err)
	}
	for _, grant := range forbidden {
		if grant == "" {
			continue
		}
		g, err := filepath.EvalSymlinks(grant)
		if err != nil {
			// A grant that does not exist yet still names where a tool
			// will be allowed; compare its cleaned form.
			g = filepath.Clean(grant)
		}
		if within(resolved, g) || within(g, resolved) {
			return fmt.Errorf("signal data directory %q overlaps %q, which tools can reach; move it outside every storage mount, the incoming directory and temporary directories", dir, grant)
		}
	}
	return nil
}

// within reports whether path is root or lies beneath it.
func within(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}
