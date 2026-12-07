//go:build !linux

package sandbox

import (
	"fmt"
	"os"
)

// InstallAndExec is unsupported on non-Linux platforms. The reexec
// helper only runs on Linux where the kernel provides the relevant
// LSMs (Landlock) and BPF filter support (seccomp).
func InstallAndExec(p *Policy, report *os.File, path string, argv, env []string) error {
	_, _, _, _, _ = p, report, path, argv, env
	return fmt.Errorf("sandbox.InstallAndExec: %w", ErrUnsupportedPlatform)
}

// IsNoNewPrivsSet is unsupported off-Linux (no /proc/self/status).
func IsNoNewPrivsSet() (bool, error) {
	return false, ErrUnsupportedPlatform
}

// ReportFile matches Linux when no report was asked for; a request for
// one is unsupported, since no helper runs here.
func ReportFile() (*os.File, error) {
	if _, ok := os.LookupEnv(ReportFDEnvVar); !ok {
		return nil, nil
	}
	return nil, ErrUnsupportedPlatform
}
