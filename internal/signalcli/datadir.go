package signalcli

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// dataDirMode is the only mode the data directory may have: it holds
// the linked device's identity keys in plaintext.
const dataDirMode fs.FileMode = 0o700

// PrepareDataDir creates dir 0700 when missing, checks it, and returns
// it with every symlink resolved; use that path from then on. It refuses
// a directory whose path holds whitespace, a quote or a control
// character, that is not absolute, is a symlink, is not owned by this
// process's user, has any group or other permission bit, sits under a
// directory another user could rename it out of, or overlaps one of
// forbidden: the paths tools are granted. Each forbidden path is
// compared after resolving symlinks, so a link cannot smuggle the data
// directory into a grant.
func PrepareDataDir(dir string, forbidden []string) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("signal data directory %q must be absolute", dir)
	}
	// JAVA_TOOL_OPTIONS carries it, split on whitespace with no quoting
	// lobslaw can rely on, so one such character could add a JVM option.
	if err := checkPathRunes(dir); err != nil {
		return "", err
	}
	dir = filepath.Clean(dir)
	if err := os.MkdirAll(dir, dataDirMode); err != nil {
		return "", fmt.Errorf("signal data directory: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", fmt.Errorf("signal data directory: %w", err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return "", fmt.Errorf("signal data directory %q is a symlink; name the directory itself", dir)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("signal data directory %q is not a directory", dir)
	}
	if perm := info.Mode().Perm(); perm&^dataDirMode != 0 {
		return "", fmt.Errorf("signal data directory %q has mode %#o; it holds identity keys and must be %#o (chmod 700 it)", dir, perm, dataDirMode)
	}
	if err := checkOwner(dir, info); err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("signal data directory: %w", err)
	}
	// A link above it can lead somewhere the configured path did not say.
	if err := checkPathRunes(resolved); err != nil {
		return "", err
	}
	for parent := filepath.Dir(resolved); ; parent = filepath.Dir(parent) {
		if err := checkAncestor(dir, parent); err != nil {
			return "", err
		}
		if parent == filepath.Dir(parent) {
			break
		}
	}
	if err := checkGrants(resolved, forbidden); err != nil {
		return "", err
	}
	return resolved, nil
}

// checkGrants refuses a data directory, as PrepareDataDir resolved it,
// that overlaps any of grants: paths a tool may reach. A grant is
// compared after resolving symlinks, so a link cannot smuggle the data
// directory into it, and one that does not exist yet still names where a
// tool will be allowed.
func checkGrants(dataDir string, grants []string) error {
	for _, grant := range grants {
		if grant == "" {
			continue
		}
		g, err := filepath.EvalSymlinks(grant)
		if err != nil {
			g = filepath.Clean(grant)
		}
		if within(dataDir, g) || within(g, dataDir) {
			return fmt.Errorf("signal data directory %q overlaps %q, which tools can reach; move it outside every tool grant, storage mount, the incoming directory and temporary directories", dataDir, grant)
		}
	}
	return nil
}

func checkPathRunes(dir string) error {
	if i := strings.IndexFunc(dir, unsafePathRune); i >= 0 {
		r, _ := utf8.DecodeRuneInString(dir[i:])
		return fmt.Errorf("signal data directory %q contains %q; use a path without whitespace, quotes or control characters", dir, r)
	}
	return nil
}

func unsafePathRune(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsControl(r) || r == '"' || r == '\'' || r == '\\' || r == utf8.RuneError
}

// within reports whether path is root or lies beneath it.
func within(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}
