//go:build !linux

package sandbox

import "fmt"

// RunRelay is unsupported off Linux: there is no network namespace to relay into.
func RunRelay(_ []string) error {
	return fmt.Errorf("sandbox.RunRelay: %w", ErrUnsupportedPlatform)
}
