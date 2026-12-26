//go:build !unix

package main

import "io/fs"

// Non-unix file metadata does not expose the unix hard-link count.
func offlineHardLinked(fs.FileInfo) (linked, ok bool) {
	return false, true
}
