package reviewcheckout

import (
	"crypto/sha1"
	"fmt"
	"hash"
	"io"
	"sort"
)

// gitEntry records the archive's original tree, including entries omitted
// from disk. A directory's Git ordering is as if its name ended with "/".
type gitEntry struct {
	name, mode string
	children   map[string]*gitEntry
	id         [sha1.Size]byte
	explicit   bool
}

func newGitDirectory() gitEntry {
	return gitEntry{mode: "40000", children: make(map[string]*gitEntry)}
}

func newGitHash(kind string, size int64) hash.Hash {
	h := sha1.New() // GitHub's Git object ID format.
	_, _ = fmt.Fprintf(h, "%s %d\x00", kind, size)
	return h
}

func (e *gitEntry) treeID() [sha1.Size]byte {
	children := make([]*gitEntry, 0, len(e.children))
	var size int64
	for _, child := range e.children {
		if child.children != nil {
			child.id = child.treeID()
		}
		children = append(children, child)
		size += int64(len(child.mode) + 1 + len(child.name) + 1 + len(child.id))
	}
	sort.Slice(children, func(i, j int) bool { return children[i].sortName() < children[j].sortName() })
	h := newGitHash("tree", size)
	for _, child := range children {
		_, _ = io.WriteString(h, child.mode+" "+child.name+"\x00")
		_, _ = h.Write(child.id[:])
	}
	var id [sha1.Size]byte
	h.Sum(id[:0])
	return id
}

func (e *gitEntry) sortName() string {
	if e.children != nil {
		return e.name + "/"
	}
	return e.name
}
