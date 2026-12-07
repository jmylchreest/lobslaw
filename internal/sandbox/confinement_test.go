package sandbox

import (
	"os"
	"os/exec"
	"slices"
	"testing"
)

func TestNilConfinementReportsUnsandboxed(t *testing.T) {
	t.Parallel()
	var c *Confinement
	if r := c.Report(); r.Sandboxed || r.String() != "none" {
		t.Errorf("nil Confinement reported %+v", r)
	}
	if err := c.Retry(exec.Command("true")); err != nil {
		t.Errorf("nil Confinement Retry = %v", err)
	}
	conf, err := Apply(exec.Command("true"), nil)
	if err != nil || conf != nil {
		t.Errorf("Apply(nil policy) = %v, %v; want nil, nil", conf, err)
	}
}

// pipedConfinement stands in for Apply's helper path, which needs Linux.
func pipedConfinement(t *testing.T, p *Policy, cmd *exec.Cmd) *Confinement {
	t.Helper()
	c := &Confinement{policy: p}
	if err := c.attachReportPipe(cmd); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestConfinementNamesTheReportFD(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("true")
	cmd.ExtraFiles = []*os.File{os.Stdin}
	c := pipedConfinement(t, &Policy{NoNewPrivs: true}, cmd)
	defer c.Report()
	if len(cmd.ExtraFiles) != 2 || cmd.ExtraFiles[1] != c.w {
		t.Fatalf("write end not appended: %v", cmd.ExtraFiles)
	}
	if !slices.Contains(cmd.Env, ReportFDEnvVar+"=4") {
		t.Errorf("env does not name fd 4: %v", cmd.Env)
	}
}

func TestConfinementReadsTheHelperReport(t *testing.T) {
	t.Parallel()
	p := &Policy{Mounts: []PolicyMount{{Path: "/srv", Read: true}}}
	cmd := exec.Command("true")
	c := pipedConfinement(t, p, cmd)
	// Written through the descriptor the child would inherit.
	if err := writeReport(cmd.ExtraFiles[c.slot], EnforcementReport{Sandboxed: true, NoNewPrivs: true, SeccompRules: 3}); err != nil {
		t.Fatal(err)
	}
	r := c.Report()
	if !r.Sandboxed || r.SeccompRules != 3 || !slices.Equal(r.Missing, []string{MechLandlock, MechLandlockScopes}) {
		t.Errorf("Report = %+v", r)
	}
	if c.r != nil || c.w != nil {
		t.Error("Report left the pipe open")
	}
}

func TestConfinementWithoutAReportMissesEverything(t *testing.T) {
	t.Parallel()
	c := pipedConfinement(t, &Policy{NoNewPrivs: true}, exec.Command("true"))
	r := c.Report()
	if r.Error == "" || !slices.Equal(r.Missing, []string{MechNoNewPrivs, MechLandlockScopes, MechSeccomp}) {
		t.Errorf("a silent helper must leave every layer unconfirmed: %+v", r)
	}
}

// A retried command must get its own pipe at the same fd; reusing the
// first attempt's would let a stale writer answer for the new child.
func TestConfinementRetryReplacesThePipe(t *testing.T) {
	t.Parallel()
	first := exec.Command("true")
	c := pipedConfinement(t, &Policy{NoNewPrivs: true}, first)
	oldW := c.w
	retry := exec.Command("true")
	retry.ExtraFiles, retry.Env = first.ExtraFiles, first.Env
	if err := c.Retry(retry); err != nil {
		t.Fatal(err)
	}
	if retry.ExtraFiles[c.slot] == oldW || first.ExtraFiles[c.slot] != oldW {
		t.Error("retry reused or overwrote the first attempt's write end")
	}
	if _, err := oldW.Write([]byte("x")); err == nil {
		t.Error("the first attempt's write end is still open")
	}
	if err := writeReport(retry.ExtraFiles[c.slot], EnforcementReport{Sandboxed: true, NoNewPrivs: true, LandlockScoped: true, SeccompRules: 1}); err != nil {
		t.Fatal(err)
	}
	if r := c.Report(); r.Error != "" || len(r.Missing) != 0 {
		t.Errorf("retry report = %+v", r)
	}
}
