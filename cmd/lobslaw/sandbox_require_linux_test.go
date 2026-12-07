//go:build linux

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
)

// markerPolicy lets /bin/sh create one file in dir under Landlock, and
// requires Landlock to have applied.
func markerPolicy(t *testing.T, dir string) *sandbox.Policy {
	t.Helper()
	p, err := (&sandbox.PolicySpec{
		Presets:    []string{"system-libs"},
		Paths:      []string{"/bin:rx", "/usr/bin:rx", dir + ":rw"},
		NoNewPrivs: true,
	}).ToPolicy()
	if err != nil {
		t.Fatal(err)
	}
	p.Require = []string{sandbox.MechLandlock}
	return p
}

func runMarker(t *testing.T, bin string, p *sandbox.Policy, marker string, env ...string) (sandbox.EnforcementReport, error) {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", "touch "+marker)
	cmd.Env = append([]string{"PATH=/usr/bin:/bin"}, env...)
	conf, err := sandbox.Apply(cmd, p)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Path = bin
	runErr := cmd.Run()
	return conf.Report(), runErr
}

// With Landlock gone the helper refuses before execve: the target never
// runs, and the refusal comes from the report, not the exit status.
func TestRequiredLandlockRefusesWhenItCannotApply(t *testing.T) {
	bin := buildHelperBinary(t, "sandboxtesthooks")
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	rep, runErr := runMarker(t, bin, markerPolicy(t, dir), marker, "LOBSLAW_TEST_LANDLOCK_OFF=1")

	if _, err := os.Stat(marker); err == nil {
		t.Fatal("SECURITY: the target ran although a required mechanism did not apply")
	}
	refused, ok := errors.AsType[*sandbox.RefusedError](rep.Err())
	if !ok || refused.Mechanism != sandbox.MechLandlock {
		t.Fatalf("report = %+v (refused %q), want a landlock refusal", rep, rep.Refused)
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](runErr); !ok || exitErr.ExitCode() != sandbox.RequireExitCode {
		t.Errorf("helper exit = %v, want %d", runErr, sandbox.RequireExitCode)
	}
}

func TestRequiredLandlockRunsWhenItApplies(t *testing.T) {
	if !landlockSupported(t) {
		t.Skip("kernel doesn't expose Landlock LSM")
	}
	bin := buildHelperBinary(t, "sandboxtesthooks")
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	rep, runErr := runMarker(t, bin, markerPolicy(t, dir), marker)
	if runErr != nil || rep.Err() != nil {
		t.Fatalf("run = %v, report = %+v", runErr, rep)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("the target did not run: %v", err)
	}
}
