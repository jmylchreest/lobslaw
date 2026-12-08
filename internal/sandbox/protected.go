package sandbox

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
)

// Protection is a set of host paths no policy but its holder's may grant.
// A component that keeps secrets or code on disk registers it while it
// runs: every policy Apply enforces, and every policy.d file loaded, is
// then refused when a grant overlaps one, whatever granted it: a preset,
// policy.d, a storage mount, an MCP server's directories or a skill.
// Paths are compared resolved, in both directions: a grant of a parent
// covers the protected path, and a grant inside it is part of it.
type Protection struct {
	name string
	// noAccess may not be granted at all; noWrite may be granted read
	// and execute, never write.
	noAccess, noWrite []string
}

var protections = struct {
	sync.RWMutex
	set map[*Protection]struct{}
}{set: make(map[*Protection]struct{})}

// Protect registers noAccess, which no other policy may grant in any
// way, and noWrite, which no other policy may grant write to. name says
// in a refusal what is protected. Release it once the holder stops.
func Protect(name string, noAccess, noWrite []string) (*Protection, error) {
	p := &Protection{name: name}
	for _, path := range noAccess {
		r, err := resolveProtected(path)
		if err != nil {
			return nil, err
		}
		p.noAccess = append(p.noAccess, r)
	}
	for _, path := range noWrite {
		r, err := resolveProtected(path)
		if err != nil {
			return nil, err
		}
		p.noWrite = append(p.noWrite, r)
	}
	protections.Lock()
	protections.set[p] = struct{}{}
	protections.Unlock()
	return p, nil
}

// Release removes the protection. Safe to call more than once.
func (p *Protection) Release() {
	protections.Lock()
	delete(protections.set, p)
	protections.Unlock()
}

func resolveProtected(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("protected path %q is not absolute", path)
	}
	r, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("protected path %q: %w", path, err)
	}
	return r, nil
}

// ProtectedError is a grant refused because it overlaps a protected path.
type ProtectedError struct {
	Grant, Protected, Name string
	Write                  bool
}

func (e *ProtectedError) Error() string {
	access := "access to"
	if e.Write {
		access = "write access to"
	}
	return fmt.Sprintf("policy grants %s %q, which overlaps %q that %s protects; no tool may be granted it", access, e.Grant, e.Protected, e.Name)
}

// ErrProtected matches every *ProtectedError with errors.Is.
var ErrProtected = errors.New("grant overlaps a protected path")

func (e *ProtectedError) Is(target error) bool { return target == ErrProtected }

// CheckProtected refuses p if any of its grants overlaps a registered
// protection other than p.Holder's.
func CheckProtected(p *Policy) error {
	if p == nil {
		return nil
	}
	protections.RLock()
	defer protections.RUnlock()
	if len(protections.set) == 0 {
		return nil
	}
	for _, g := range policyGrants(p) {
		resolved := resolveGrant(g.path)
		for pr := range protections.set {
			if pr == p.Holder {
				continue
			}
			for _, prot := range pr.noAccess {
				if overlaps(resolved, prot) {
					return &ProtectedError{Grant: g.path, Protected: prot, Name: pr.name, Write: g.write}
				}
			}
			if !g.write {
				continue
			}
			for _, prot := range pr.noWrite {
				if overlaps(resolved, prot) {
					return &ProtectedError{Grant: g.path, Protected: prot, Name: pr.name, Write: true}
				}
			}
		}
	}
	return nil
}

type grant struct {
	path  string
	write bool
}

// policyGrants is every path p gives access to, with whether it may be
// written, as Landlock and the private root read them.
func policyGrants(p *Policy) []grant {
	out := make([]grant, 0, len(p.Mounts)+len(p.AllowedPaths))
	for _, m := range p.Mounts {
		if m.Read || m.Write || m.Exec {
			out = append(out, grant{m.Path, m.Write})
		}
	}
	for _, path := range p.AllowedPaths {
		out = append(out, grant{path, !slices.Contains(p.ReadOnlyPaths, path)})
	}
	return out
}

// resolveGrant is where a grant leads on the host. One that does not
// exist yet still names where a tool will be allowed: its deepest
// existing ancestor is resolved and the rest kept.
func resolveGrant(path string) string {
	path = filepath.Clean(path)
	for dir, rest := path, ""; ; {
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return path
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
	}
}

func overlaps(a, b string) bool { return pathWithin(a, b) || pathWithin(b, a) }
