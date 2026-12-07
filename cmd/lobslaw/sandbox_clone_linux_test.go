//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
	"github.com/jmylchreest/lobslaw/internal/sandbox/sandboxtest"
)

const cloneProbeEnv = "LOBSLAW_TEST_CLONE_PROBE"

// The confined target for TestTheTargetCannotMakeANestedNamespace is
// this test binary, re-executed with the probe variable set.
func init() {
	if os.Getenv(cloneProbeEnv) == "" {
		return
	}
	// A null args pointer fails before any process exists, so this is safe where clone3 is allowed.
	_, _, clone3 := unix.Syscall(unix.SYS_CLONE3, 0, 0, 0)
	nested := exec.Command("/bin/true")
	nested.SysProcAttr = &syscall.SysProcAttr{Cloneflags: unix.CLONE_NEWUSER}
	plain := exec.Command("/bin/true").Run()
	fmt.Printf("clone3=%s newuser=%s plain=%v\n", clone3, errnoName(nested.Run()), plain)
	os.Exit(0)
}

func errnoName(err error) string {
	if errno, ok := errors.AsType[syscall.Errno](err); ok {
		return errno.Error()
	}
	return fmt.Sprint(err)
}

// A nested user namespace hands back a full capability set, so the
// filter must refuse clone with CLONE_NEW* and send clone3 to its
// clone fallback, while threads and fork+exec keep working.
func TestTheTargetCannotMakeANestedNamespace(t *testing.T) {
	sandboxtest.RequireUserNS(t)
	bin := buildHelperBinary(t)
	p := &sandbox.Policy{
		Namespaces: sandbox.NamespaceSet{User: true, PID: true},
		NoNewPrivs: true, Seccomp: sandbox.DefaultSeccompPolicy,
	}
	_, out := runConfinedEnv(t, bin, p, []string{cloneProbeEnv + "=1"}, os.Args[0])
	want := fmt.Sprintf("clone3=%s newuser=%s plain=<nil>", syscall.ENOSYS, syscall.EPERM)
	if !strings.Contains(out, want) {
		t.Errorf("SECURITY: probe output %q, want it to contain %q", strings.TrimSpace(out), want)
	}
}
