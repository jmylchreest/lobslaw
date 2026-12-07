//go:build linux

package sandbox

import (
	"errors"
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Securebits from linux/securebits.h, which x/sys/unix does not export.
const (
	secbitNoRoot              = 1 << 0
	secbitNoRootLocked        = 1 << 1
	secbitNoSetuidFixup       = 1 << 2
	secbitNoSetuidFixupLocked = 1 << 3

	secbitsNoRootLocked = secbitNoRoot | secbitNoRootLocked | secbitNoSetuidFixup | secbitNoSetuidFixupLocked
)

// maxCaps bounds the bounding-set walk: v3 capability masks are 64 bits.
const maxCaps = 64

// syscall6 is unix.Syscall6, for the calling thread, or
// syscall.AllThreadsSyscall6, for every thread of a process that keeps
// running.
type syscall6 func(trap, a1, a2, a3, a4, a5, a6 uintptr) (r1, r2 uintptr, err syscall.Errno)

// Package-level so the pointers handed to an indirect syscall never move.
var (
	capsetHeader = unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	capsetEmpty  [2]unix.CapUserData
)

// dropCapabilities empties every capability set on the threads sys runs
// on, so a process that is uid 0 in its user namespace holds nothing and
// regains nothing on exec. The caller must have set NoNewPrivs; with
// unix.Syscall6 it must also hold the thread (runtime.LockOSThread).
func dropCapabilities(sys syscall6) error {
	eff, _, _, err := capget()
	if err != nil {
		return err
	}
	// Both need CAP_SETPCAP, so before capset; without it NoNewPrivs already stops exec granting any.
	if eff&(1<<unix.CAP_SETPCAP) != 0 {
		bits, err := unix.PrctlRetInt(unix.PR_GET_SECUREBITS, 0, 0, 0, 0)
		if err != nil {
			return fmt.Errorf("read securebits: %w", err)
		}
		if err := prctl(sys, unix.PR_SET_SECUREBITS, uintptr(bits|secbitsNoRootLocked), 0); err != nil {
			return fmt.Errorf("set securebits: %w", err)
		}
		_, last, err := boundingSet()
		if err != nil {
			return err
		}
		for c := range last + 1 {
			if err := prctl(sys, unix.PR_CAPBSET_DROP, uintptr(c), 0); err != nil {
				return fmt.Errorf("drop capability %d from the bounding set: %w", c, err)
			}
		}
	}
	// EINVAL is a kernel before 4.3, which has no ambient set to clear.
	if err := prctl(sys, unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_CLEAR_ALL, 0); err != nil && !errors.Is(err, unix.EINVAL) {
		return fmt.Errorf("clear ambient capabilities: %w", err)
	}
	if _, _, e := sys(unix.SYS_CAPSET, uintptr(unsafe.Pointer(&capsetHeader)), uintptr(unsafe.Pointer(&capsetEmpty[0])), 0, 0, 0, 0); e != 0 {
		return fmt.Errorf("capset: %w", e)
	}
	return nil
}

func prctl(sys syscall6, option, arg2, arg3 uintptr) error {
	if _, _, e := sys(unix.SYS_PRCTL, option, arg2, arg3, 0, 0, 0); e != 0 {
		return e
	}
	return nil
}

// capsCleared asks the kernel whether the calling thread holds no
// capability in any set. It uses syscalls rather than /proc because
// Landlock may already deny /proc, and /proc/self is the leader thread.
func capsCleared() bool {
	eff, prm, inh, err := capget()
	if err != nil || eff|prm|inh != 0 {
		return false
	}
	bnd, last, err := boundingSet()
	if err != nil || bnd != 0 {
		return false
	}
	for c := range last + 1 {
		set, err := unix.PrctlRetInt(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_IS_SET, uintptr(c), 0, 0)
		if errors.Is(err, unix.EINVAL) {
			return true
		}
		if err != nil || set != 0 {
			return false
		}
	}
	return true
}

// capget returns the calling thread's effective, permitted and
// inheritable sets.
func capget() (eff, prm, inh uint64, err error) {
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	if err := unix.Capget(&hdr, &data[0]); err != nil {
		return 0, 0, 0, fmt.Errorf("capget: %w", err)
	}
	join := func(lo, hi uint32) uint64 { return uint64(hi)<<32 | uint64(lo) }
	return join(data[0].Effective, data[1].Effective),
		join(data[0].Permitted, data[1].Permitted),
		join(data[0].Inheritable, data[1].Inheritable), nil
}

// boundingSet reads the calling thread's bounding set and the kernel's
// last capability. The kernel answers EINVAL past cap_last_cap, so this
// needs no /proc read, which Landlock may already deny.
func boundingSet() (set uint64, last int, err error) {
	for c := range maxCaps {
		in, err := unix.PrctlRetInt(unix.PR_CAPBSET_READ, uintptr(c), 0, 0, 0)
		if errors.Is(err, unix.EINVAL) && c > 0 {
			return set, c - 1, nil
		}
		if err != nil {
			return 0, 0, fmt.Errorf("read bounding capability %d: %w", c, err)
		}
		if in == 1 {
			set |= 1 << c
		}
	}
	return set, maxCaps - 1, nil
}
