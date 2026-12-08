package sandbox

import (
	"path/filepath"
	"slices"
	"strings"
)

// rootGrant is one path a private root holds, with the access the
// policy gives it anywhere: Mounts and AllowedPaths naming one path
// add up, as their Landlock rules do.
type rootGrant struct {
	Path        string
	Write, Exec bool
}

// rootGrants lists what a private root for p would hold, parents
// before their children. Nil when p needs none: no user namespace to
// build it in, no paths, or a grant of / itself, which leaves nothing
// to hide.
func rootGrants(p *Policy) []rootGrant {
	if p == nil || !p.Namespaces.User {
		return nil
	}
	byPath := map[string]rootGrant{}
	add := func(path string, write, exec bool) {
		if !filepath.IsAbs(path) {
			return
		}
		path = filepath.Clean(path)
		g := byPath[path]
		byPath[path] = rootGrant{Path: path, Write: g.Write || write, Exec: g.Exec || exec}
	}
	for _, m := range p.Mounts {
		if m.Read || m.Write || m.Exec {
			add(m.Path, m.Write, m.Exec)
		}
	}
	// landlock.RODirs and RWDirs both grant execute.
	for _, path := range p.AllowedPaths {
		add(path, !slices.Contains(p.ReadOnlyPaths, path), true)
	}
	if _, all := byPath["/"]; all || len(byPath) == 0 {
		return nil
	}
	out := make([]rootGrant, 0, len(byPath))
	for _, g := range byPath {
		out = append(out, g)
	}
	// A parent sorts before its children: "/a" < "/a-b" < "/a/b".
	slices.SortFunc(out, func(a, b rootGrant) int { return strings.Compare(a.Path, b.Path) })
	return out
}
