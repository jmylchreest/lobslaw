//go:build unix

package signalcli

import (
	"errors"

	"golang.org/x/sys/unix"
)

// searchable reports whether this process, as its effective user and
// groups, may look up names in dir: what signal-cli, the same user,
// needs to reach anything under it.
func searchable(dir string) bool {
	return !errors.Is(unix.Faccessat(unix.AT_FDCWD, dir, unix.X_OK, unix.AT_EACCESS), unix.EACCES)
}
