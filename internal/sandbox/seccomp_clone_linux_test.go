//go:build linux

package sandbox

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

const seccompProbeEnv = "LOBSLAW_TEST_SECCOMP_PROBE"

var cloneNamespaceFlagList = []struct {
	name string
	bit  uintptr
}{
	{"NEWUSER", unix.CLONE_NEWUSER}, {"NEWNS", unix.CLONE_NEWNS}, {"NEWPID", unix.CLONE_NEWPID},
	{"NEWNET", unix.CLONE_NEWNET}, {"NEWUTS", unix.CLONE_NEWUTS}, {"NEWIPC", unix.CLONE_NEWIPC},
	{"NEWCGROUP", unix.CLONE_NEWCGROUP}, {"NEWTIME", unix.CLONE_NEWTIME},
}

// The filter can't be removed, so the test binary installs it in a
// re-executed copy of itself and reports what clone does there.
func init() {
	if os.Getenv(seccompProbeEnv) == "" {
		return
	}
	if _, err := installSeccomp(&Policy{Seccomp: DefaultSeccompPolicy}); err != nil {
		fmt.Println("install:", err)
		os.Exit(1)
	}
	for _, f := range cloneNamespaceFlagList {
		cmd := exec.Command("/bin/true")
		cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: f.bit}
		// Go reaches CLONE_NEWTIME through clone3, which the filter answers with ENOSYS.
		err := cmd.Run()
		fmt.Printf("%s=%v\n", f.name, errors.Is(err, syscall.EPERM) || (f.bit == unix.CLONE_NEWTIME && errors.Is(err, syscall.ENOSYS)))
	}
	fmt.Printf("plain=%v\n", exec.Command("/bin/true").Run())
	os.Exit(0)
}

func TestSeccompRefusesEveryNamespaceFlagOnClone(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("unprivileged, the kernel refuses most flags itself and the filter proves nothing")
	}
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), seccompProbeEnv+"=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("probe: %v\n%s", err, out)
	}
	for _, f := range cloneNamespaceFlagList {
		if want := f.name + "=true"; !strings.Contains(string(out), want) {
			t.Errorf("SECURITY: clone with CLONE_%s was not refused:\n%s", f.name, out)
		}
	}
	if !strings.Contains(string(out), "plain=<nil>") {
		t.Errorf("an ordinary fork+exec broke under the filter:\n%s", out)
	}
}
