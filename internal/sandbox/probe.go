//go:build linux

package sandbox

import (
	"os"
	"strconv"
	"strings"

	llsyscall "github.com/landlock-lsm/go-landlock/landlock/syscall"
	"golang.org/x/sys/unix"
)

// CapabilityReport describes what sandbox enforcement mechanisms
// are available on this kernel / build / runtime. Exposed via the
// debug_sandbox tool so operators can confirm the stack is
// genuinely active rather than silently no-oping.
type CapabilityReport struct {
	OS                      string `json:"os"`
	KernelVersion           string `json:"kernel_version,omitempty"`
	LandlockSupported       bool   `json:"landlock_supported"`
	LandlockABIVersion      int    `json:"landlock_abi_version,omitempty"`
	SeccompSupported        bool   `json:"seccomp_supported"`
	NoNewPrivsSupported     bool   `json:"no_new_privs_supported"`
	UserNamespacesSupported bool   `json:"user_namespaces_supported"`
	NetNamespacesSupported  bool   `json:"net_namespaces_supported"`
	// PrivateRootSupported is false from Probe; PrivateRootWorks answers
	// it by building one, which Probe, called freely, does not do.
	PrivateRootSupported bool   `json:"private_root_supported"`
	CgroupV2Mounted      bool   `json:"cgroup_v2_mounted"`
	DaemonUnderSandbox   bool   `json:"daemon_under_sandbox"`
	SandboxMode          string `json:"sandbox_mode"` // "enforces-tools" | "none"
}

// Probe reports the live capabilities of the host. Safe to call
// repeatedly — no side effects, no process state changes. Works
// only on Linux; apply_other.go supplies a stub for other OSes.
func Probe() CapabilityReport {
	r := CapabilityReport{
		OS:          "linux",
		SandboxMode: "enforces-tools",
	}
	if v, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		r.KernelVersion = strings.TrimSpace(string(v))
	}

	// The SYSCALL is the authority, not securityfs.
	//
	// /sys/kernel/security is not mounted in an ordinary container,
	// so reading it reported landlock_supported: false on a host
	// enforcing landlock perfectly well — and sent a reader looking
	// for a missing kernel feature when the real fault was the
	// ruleset being asked for something invalid. The syscall answers
	// from the kernel the process is actually running under.
	if abi := landlockABIVersion(); abi > 0 {
		r.LandlockSupported = true
		r.LandlockABIVersion = abi
	} else if _, err := os.Stat("/sys/kernel/security/landlock"); err == nil {
		// Fallback for a kernel whose syscall is blocked (seccomp, or
		// a runtime that filters it) while securityfs is still
		// readable. The version comes from the file in that case:
		// reporting support without it would leave the report saying
		// less than the host could tell us.
		r.LandlockSupported = true
		r.LandlockABIVersion = readLandlockABI()
	}

	// Seccomp probe: SECCOMP_GET_ACTION_AVAIL via seccomp(2) would
	// be ideal, but any SECCOMP_SET_MODE_FILTER prctl being
	// supported at all is sufficient. /proc/self/status carries a
	// Seccomp line: 0=disabled, 2=filtered.
	if raw, err := os.ReadFile("/proc/self/status"); err == nil {
		for line := range strings.SplitSeq(string(raw), "\n") {
			if strings.HasPrefix(line, "Seccomp:") {
				r.SeccompSupported = true
				if strings.Contains(line, "\t2") {
					r.DaemonUnderSandbox = true
				}
				break
			}
		}
	}

	// PR_SET_NO_NEW_PRIVS is universally supported on any kernel
	// that can run Go programs, but prove it with an actual prctl.
	if err := unix.Prctl(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0); err == nil {
		r.NoNewPrivsSupported = true
	}

	r.UserNamespacesSupported = userNamespacesAvailable()
	// The namespace file exists only on a kernel built with network namespaces.
	if _, err := os.Stat("/proc/self/ns/net"); err == nil {
		r.NetNamespacesSupported = true
	}

	// cgroup v2 presence check — /sys/fs/cgroup/cgroup.controllers
	// exists on v2 systems; absent on legacy v1-only hosts.
	if _, err := os.Stat("/sys/fs/cgroup/cgroup.controllers"); err == nil {
		r.CgroupV2Mounted = true
	}

	return r
}

// readLandlockABI attempts to determine the kernel's landlock ABI
// version. Falls back to 0 when landlock isn't compiled in or the
// kernel is too old. A non-zero value implies Landlock is real and
// usable for filesystem restriction.
// landlockABIVersion asks the kernel directly.
//
// landlock_create_ruleset(NULL, 0, LANDLOCK_CREATE_RULESET_VERSION)
// is a pure query: it creates nothing and changes no process state,
// which is what makes it safe on a probe path called for a debug
// tool.
func landlockABIVersion() int {
	v, err := llsyscall.LandlockGetABIVersion()
	if err != nil || v <= 0 {
		return 0
	}
	return v
}

// readLandlockABI reads the securityfs entry, for the fallback above.
func readLandlockABI() int {
	v, _ := readIntFile("/sys/kernel/security/landlock/abi_version")
	return v
}

// userNamespacesAvailable reads the sysctls that switch user namespaces
// off. Skills clone into one, so a host with them off fails every skill.
func userNamespacesAvailable() bool {
	if limit, ok := readIntFile("/proc/sys/user/max_user_namespaces"); !ok || limit == 0 {
		return false
	}
	// Debian-family kernels only; elsewhere the file is absent and unprivileged use is allowed.
	if os.Geteuid() != 0 {
		if allowed, ok := readIntFile("/proc/sys/kernel/unprivileged_userns_clone"); ok && allowed == 0 {
			return false
		}
	}
	return true
}

// readIntFile parses a single-integer proc or sysfs file.
func readIntFile(path string) (int, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	v, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	return v, err == nil
}
