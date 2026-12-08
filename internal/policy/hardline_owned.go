package policy

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
)

// ownedDirs are directories lobslaw's own components hold secrets in,
// registered while those components run. Every local node contributes
// its own; a second node must not drop the first one's.
var ownedDirs = struct {
	sync.RWMutex
	dirs map[ownedDir]int
}{dirs: make(map[ownedDir]int)}

type ownedDir struct {
	pattern, detail, root string
}

// ProtectDir puts dir, and everything under it, beneath the floor: no
// operator rule or approval lets a tool name it. pattern names the
// protection in logs; detail is the explanation the model sees. Release
// only after whatever owns dir has stopped.
func ProtectDir(pattern, detail, dir string) (release func(), err error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("protected directory is empty")
	}
	root, err := resolveExistingPath(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve protected directory: %w", err)
	}
	owned := ownedDir{pattern: pattern, detail: detail, root: root}
	ownedDirs.Lock()
	ownedDirs.dirs[owned]++
	ownedDirs.Unlock()
	return sync.OnceFunc(func() {
		ownedDirs.Lock()
		defer ownedDirs.Unlock()
		ownedDirs.dirs[owned]--
		if ownedDirs.dirs[owned] == 0 {
			delete(ownedDirs.dirs, owned)
		}
	}), nil
}

// checkOwnedDir refuses a resolved path inside a protected directory.
func checkOwnedDir(path string) error {
	ownedDirs.RLock()
	defer ownedDirs.RUnlock()
	for d := range ownedDirs.dirs {
		if path == d.root || strings.HasPrefix(path, d.root+string(filepath.Separator)) {
			return &HardlineError{Pattern: d.pattern, Detail: d.detail}
		}
	}
	return nil
}
