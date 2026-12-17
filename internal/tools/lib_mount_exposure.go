package tools

import (
	"context"
	"io"
	"os"
	"path/filepath"

	"github.com/jmylchreest/lobslaw/internal/turn"
)

type untrustedMountRoot struct {
	root     string
	realRoot string
}

// SetUntrustedRoots changes exposure only; runtime mounts cannot override operator declarations.
func (r *MountResolver) SetUntrustedRoots(paths []string) {
	roots := make([]untrustedMountRoot, 0, len(paths))
	for _, path := range paths {
		entry := untrustedMountRoot{root: filepath.Clean(path)}
		if real, err := filepath.EvalSymlinks(entry.root); err == nil {
			entry.realRoot = real
		}
		// Missing roots remain conservative; mounted paths are resolved again on every read.
		roots = append(roots, entry)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.untrusted = roots
}

// SetInboundRoots marks directories that hold channel-delivered files as untrusted; a missing directory exposes nothing.
func (r *MountResolver) SetInboundRoots(paths []string) {
	roots := make([]untrustedMountRoot, 0, len(paths))
	for _, path := range paths {
		// DECISION: writers resolve a relative dir against the cwd, so Abs matches them; if Abs fails the root is dropped, as no file can be matched to it.
		abs, err := filepath.Abs(path)
		if err != nil {
			continue
		}
		entry := untrustedMountRoot{root: abs}
		if real, err := filepath.EvalSymlinks(entry.root); err == nil {
			entry.realRoot = real
		}
		roots = append(roots, entry)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.inbound = roots
}

func includeMountExposure(ctx context.Context, tool, path string, recursive bool) {
	if resolver := activeMountResolver.Load(); resolver != nil {
		exposed, _ := resolver.pathExposure(path, recursive)
		turn.IncludeExposure(ctx, exposed, tool)
	}
}

func (t FileTarget) includeExposure(ctx context.Context, tool string, opened *os.File) {
	resolver := activeMountResolver.Load()
	if resolver == nil {
		return
	}
	exposed, real := resolver.pathExposure(t.Path, false)
	if !exposed && real != "" && opened != nil {
		actual, actualErr := opened.Stat()
		current, currentErr := os.Stat(real)
		// A changed path cannot prove that the pinned handle still refers to trusted contents.
		exposed = actualErr != nil || currentErr != nil || !os.SameFile(actual, current)
	}
	turn.IncludeExposure(ctx, exposed, tool)
}

func (r *MountResolver) pathExposure(path string, recursive bool) (bool, string) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var real string
	for _, entry := range r.inbound {
		if real == "" {
			real, _ = filepath.EvalSymlinks(path)
		}
		// A root that does not exist yet has no files, so only an existing one can match by real path.
		realRoot, _ := filepath.EvalSymlinks(entry.root)
		for _, root := range [3]string{entry.root, entry.realRoot, realRoot} {
			if root == "" {
				continue
			}
			if mountContainsPath(path, root) || real != "" && mountContainsPath(real, root) {
				return true, real
			}
			if recursive && (mountContainsPath(root, path) || real != "" && mountContainsPath(root, real)) {
				return true, real
			}
		}
	}
	for _, entry := range r.untrusted {
		if real == "" {
			var err error
			real, err = filepath.EvalSymlinks(path)
			if err != nil {
				// Unknown origin cannot prove trust when an untrusted mount is configured.
				return true, ""
			}
		}
		realRoot, err := filepath.EvalSymlinks(entry.root)
		if err != nil {
			return true, real
		}
		for _, root := range [3]string{entry.root, entry.realRoot, realRoot} {
			if root == "" {
				continue
			}
			if mountContainsPath(path, root) || mountContainsPath(real, root) {
				return true, real
			}
			// Recursive tools can read a nested mount without naming its label in their arguments.
			if recursive && (mountContainsPath(root, path) || mountContainsPath(root, real)) {
				return true, real
			}
		}
	}
	return false, real
}

func mountContainsPath(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

// readExposingFile reads through one handle, so the bytes returned are the ones the exposure check saw.
func readExposingFile(ctx context.Context, tool, path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	FileTarget{Path: path}.includeExposure(ctx, tool, f)
	return io.ReadAll(f)
}
