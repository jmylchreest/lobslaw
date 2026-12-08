//go:build !linux

package sandbox

import "errors"

// PrivateRootWorks is false off Linux, which has no sandbox.
func PrivateRootWorks() bool { return false }

func runRootProbe([]string) error {
	return errors.New("no private root off Linux")
}
