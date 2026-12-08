//go:build unix

package signalcli

import (
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

func checkOwner(dir string, info fs.FileInfo) error {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("signal data directory %q: cannot read its owner", dir)
	}
	if uid := os.Geteuid(); int(st.Uid) != uid {
		return fmt.Errorf("signal data directory %q is owned by uid %d, not this process's uid %d", dir, st.Uid, uid)
	}
	return nil
}

// checkAncestor refuses a directory above the data directory that a user
// other than root and this one owns, or that others may write without
// the sticky bit: either could rename the data directory away and put
// another in its place.
func checkAncestor(dataDir, parent string) error {
	info, err := os.Lstat(parent)
	if err != nil {
		return fmt.Errorf("signal data directory %q: %w", dataDir, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("signal data directory %q: cannot read the owner of %q", dataDir, parent)
	}
	if st.Uid != 0 && int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("signal data directory %q is under %q, owned by uid %d, who could replace it", dataDir, parent, st.Uid)
	}
	if info.Mode().Perm()&0o022 != 0 && info.Mode()&fs.ModeSticky == 0 {
		return fmt.Errorf("signal data directory %q is under %q, which other users can write; they could replace it", dataDir, parent)
	}
	return nil
}
