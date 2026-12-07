//go:build linux

package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/execretry"
	"github.com/jmylchreest/lobslaw/internal/sandbox"
)

// copyTrue gives the test an executable it can grant by exact path.
func copyTrue(t testing.TB) string {
	t.Helper()
	data, err := os.ReadFile("/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "true")
	if err := os.WriteFile(p, data, 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

// confinedTrue is a Landlock + seccomp + NoNewPrivs policy that lets
// target run and nothing else of note.
func confinedTrue(t testing.TB, target string) *sandbox.Policy {
	t.Helper()
	p, err := (&sandbox.PolicySpec{Presets: []string{"system-libs"}, Paths: []string{target + ":rx"}, NoNewPrivs: true}).ToPolicy()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// runConfined applies p to argv, points the reexec at the built helper
// (inside go test /proc/self/exe is the test binary), and runs it.
func runConfined(t *testing.T, bin string, p *sandbox.Policy, argv ...string) (sandbox.EnforcementReport, string) {
	t.Helper()
	return runConfinedEnv(t, bin, p, nil, argv...)
}

// runConfinedEnv is runConfined with extra environment for the helper and target.
func runConfinedEnv(t *testing.T, bin string, p *sandbox.Policy, env []string, argv ...string) (sandbox.EnforcementReport, string) {
	t.Helper()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append([]string{"PATH=/usr/sbin:/usr/bin:/bin"}, env...)
	conf, err := sandbox.Apply(cmd, p)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Path = bin
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	runErr := cmd.Run()
	rep := conf.Report()
	if runErr != nil {
		t.Fatalf("run: %v\n%s", runErr, out.String())
	}
	return rep, out.String()
}

// The report says what the kernel applied, read back by the helper,
// not what the policy asked for.
func TestEnforcementReportFromARealReexec(t *testing.T) {
	if !landlockSupported(t) {
		t.Skip("kernel doesn't expose Landlock LSM")
	}
	bin := buildHelperBinary(t)
	target := copyTrue(t)
	rep, _ := runConfined(t, bin, confinedTrue(t, target), target)
	if !rep.Sandboxed || rep.LandlockABI <= 0 || rep.LandlockRules <= 0 || rep.SeccompRules <= 0 || !rep.NoNewPrivs {
		t.Errorf("report = %+v, want Landlock, seccomp and NoNewPrivs applied", rep)
	}
	if rep.Error != "" || len(rep.Missing) != 0 {
		t.Errorf("report = %+v, want no error and nothing missing", rep)
	}
}

// The report descriptor and its variable end at the helper. A target
// that writes to fd 3 anyway must not be able to add to the report.
func TestTheReportChannelNeverReachesTheTarget(t *testing.T) {
	bin := buildHelperBinary(t)
	p := &sandbox.Policy{NoNewPrivs: true, Seccomp: sandbox.DefaultSeccompPolicy}
	script := `if [ -e /proc/$$/fd/3 ]; then echo LEAK-FD; fi
if [ -n "${LOBSLAW_SANDBOX_REPORT_FD+set}" ]; then echo LEAK-ENV; fi
if [ -n "${LOBSLAW_SANDBOX_POLICY+set}" ]; then echo LEAK-POLICY; fi
echo '{"sandboxed":true,"landlock_abi":9}' >&3 2>/dev/null
echo ran`
	rep, out := runConfined(t, bin, p, "/bin/sh", "-c", script)
	if strings.Contains(out, "LEAK") || !strings.Contains(out, "ran") {
		t.Errorf("target saw the report channel:\n%s", out)
	}
	if rep.Error != "" || rep.LandlockABI != 0 || !rep.NoNewPrivs || rep.SeccompRules == 0 {
		t.Errorf("report = %+v, want the helper's own, unforged", rep)
	}
}

// ETXTBSY on the first attempt: the retried command gets its own pipe
// and the report still arrives.
func TestARetriedCommandStillReports(t *testing.T) {
	bin := buildHelperBinary(t)
	busy, err := os.OpenFile(filepath.Join(t.TempDir(), "busy"), os.O_CREATE|os.O_WRONLY, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = busy.Close() })
	data, err := os.ReadFile("/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := busy.Write(data); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("/bin/true")
	cmd.Env = []string{}
	conf, err := sandbox.Apply(cmd, &sandbox.Policy{NoNewPrivs: true, Seccomp: sandbox.DefaultSeccompPolicy})
	if err != nil {
		t.Fatal(err)
	}
	// Held open for writing, so the first execve fails with ETXTBSY.
	cmd.Path = busy.Name()
	retries := 0
	err = execretry.RunWith(context.Background(), cmd, func(c *exec.Cmd) error {
		retries++
		c.Path = bin
		return conf.Retry(c)
	})
	rep := conf.Report()
	if err != nil {
		t.Fatalf("RunWith: %v", err)
	}
	if retries == 0 {
		t.Fatal("the first attempt did not fail, so nothing was retried")
	}
	if rep.Error != "" || !rep.NoNewPrivs || rep.SeccompRules == 0 {
		t.Errorf("report after retry = %+v", rep)
	}
}

// Apply + Start + Report per tool call: the pipe, the decode and the
// helper reexec, with allocations reported.
func BenchmarkApplyReport(b *testing.B) {
	bin := buildHelperBinary(b)
	p := &sandbox.Policy{NoNewPrivs: true, Seccomp: sandbox.DefaultSeccompPolicy}
	b.ReportAllocs()
	for b.Loop() {
		cmd := exec.Command("/bin/true")
		cmd.Env = []string{}
		conf, err := sandbox.Apply(cmd, p)
		if err != nil {
			b.Fatal(err)
		}
		cmd.Path = bin
		if err := cmd.Run(); err != nil {
			b.Fatal(err)
		}
		if rep := conf.Report(); rep.Error != "" {
			b.Fatal(rep.Error)
		}
	}
}
