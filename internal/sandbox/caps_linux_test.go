//go:build linux

package sandbox

import (
	"runtime"
	"testing"

	"golang.org/x/sys/unix"
)

// onDisposableThread runs f on a thread that dies with its goroutine,
// so what f drops never reaches the rest of the test process.
func onDisposableThread(f func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Never unlocked: the runtime then retires the thread with the goroutine.
		runtime.LockOSThread()
		f()
	}()
	<-done
}

func holdsSetpcap(t *testing.T) bool {
	t.Helper()
	eff, _, _, err := capget()
	if err != nil {
		t.Fatal(err)
	}
	return eff&(1<<unix.CAP_SETPCAP) != 0
}

func TestDropCapabilitiesEmptiesEverySetAndLocksNoRoot(t *testing.T) {
	if !holdsSetpcap(t) {
		t.Skip("needs CAP_SETPCAP, as the helper has as uid 0 in its user namespace")
	}
	var (
		err     error
		cleared bool
		bits    int
	)
	onDisposableThread(func() {
		if err = dropCapabilities(unix.Syscall6); err != nil {
			return
		}
		cleared = capsCleared()
		bits, err = unix.PrctlRetInt(unix.PR_GET_SECUREBITS, 0, 0, 0, 0)
	})
	if err != nil {
		t.Fatal(err)
	}
	if !cleared {
		t.Error("SECURITY: a capability set is not empty after the drop")
	}
	if bits&secbitsNoRootLocked != secbitsNoRootLocked {
		t.Errorf("securebits = %#x, want %#x set", bits, secbitsNoRootLocked)
	}
	if !holdsSetpcap(t) {
		t.Fatal("the drop leaked past its thread into the test process")
	}
}

// A helper without CAP_SETPCAP cannot touch the bounding set. It still
// succeeds, holds nothing, and the report does not claim a full drop.
func TestDropCapabilitiesWithoutSetpcap(t *testing.T) {
	var (
		err           error
		eff, prm, bnd uint64
		cleared       bool
	)
	onDisposableThread(func() {
		hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
		var empty [2]unix.CapUserData
		if err = unix.Capset(&hdr, &empty[0]); err != nil {
			return
		}
		if err = dropCapabilities(unix.Syscall6); err != nil {
			return
		}
		if eff, prm, _, err = capget(); err != nil {
			return
		}
		if bnd, _, err = boundingSet(); err != nil {
			return
		}
		cleared = capsCleared()
	})
	if err != nil {
		t.Fatal(err)
	}
	if eff|prm != 0 {
		t.Errorf("effective %#x, permitted %#x, want both empty", eff, prm)
	}
	if bnd != 0 && cleared {
		t.Error("the report would claim caps_dropped with a bounding set left")
	}
}
