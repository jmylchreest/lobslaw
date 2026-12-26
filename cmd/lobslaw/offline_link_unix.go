//go:build unix

package main

import (
	"io/fs"
	"syscall"
)

// offlineHardLinked reports whether the file has more than one hard link; ok is false if unknown.
func offlineHardLinked(info fs.FileInfo) (linked, ok bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false, false
	}
	return st.Nlink > 1, true
}
