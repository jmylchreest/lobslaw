//go:build !unix

package signalcli

import (
	"errors"
	"io/fs"
)

// Without unix ownership and mode bits the key directory's exposure
// cannot be checked, so it is refused rather than assumed.
func checkOwner(string, fs.FileInfo) error {
	return errors.New("the signal channel needs a unix host")
}

func checkAncestor(string, string) error {
	return errors.New("the signal channel needs a unix host")
}
