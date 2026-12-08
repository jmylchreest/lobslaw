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
