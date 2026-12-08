//go:build linux

package sandbox

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"syscall"

	seccomp "github.com/elastic/go-seccomp-bpf"
	"github.com/elastic/go-seccomp-bpf/arch"
	"github.com/landlock-lsm/go-landlock/landlock"
	llsyscall "github.com/landlock-lsm/go-landlock/landlock/syscall"
	"golang.org/x/sys/unix"

	"github.com/jmylchreest/lobslaw/internal/sandbox/netfilter"
)

// InstallAndExec is the child-side of the reexec sandbox helper. It
// runs inside the spawned subprocess (post-fork, after namespace
// setup done by Apply's Cloneflags) and performs the enforcement
// installs that Go's stdlib doesn't expose via SysProcAttr:
//
//  1. PR_SET_NO_NEW_PRIVS (prereq for Landlock; blocks setuid)
//  2. In a network namespace: lo up, and the proxy relay when env
//     routes through the egress socket (relay_linux.go)
//  3. In a user namespace with paths, a private root holding only
//     those paths (root_linux.go)
//  4. Landlock filesystem restriction (see Phase 4.5.5b), with signal
//     and abstract-socket scopes from ABI 6
//  5. nftables egress rules, when the policy filters the network
//  6. Dropping every capability (caps_linux.go)
//  7. Seccomp BPF syscall filter (see Phase 4.5.5c)
//
// Then it calls execve(path, argv, env). On success this function
// does not return — the target binary takes over the process.
//
// Order is load-bearing: Landlock install requires NoNewPrivs; seccomp
// is installed last so a future tightening of its deny-list can never
// accidentally block Landlock's own syscalls.
//
// The caller (cmd/lobslaw sandbox-exec subcommand) is responsible for
// clearing any transport env vars (e.g. LOBSLAW_SANDBOX_POLICY)
// before calling this, so the target binary inherits a clean env.
// The caller must exit on error; the thread may already be restricted.
//
// report, when non-nil, receives what was installed before execve or
// before an install error returns, and is closed either way.
func InstallAndExec(p *Policy, report *os.File, path string, argv, env []string) error {
	if p == nil {
		return fmt.Errorf("InstallAndExec: nil Policy")
	}
	if path == "" {
		return fmt.Errorf("InstallAndExec: empty target path")
	}
	if len(argv) == 0 {
		return fmt.Errorf("InstallAndExec: empty argv (argv[0] is required)")
	}

	// NoNewPrivs and filesystem restrictions apply to an OS thread. Keep
	// that thread through exec, and never return it to the pool on failure.
	runtime.LockOSThread()

	rep, env, err := install(p, env)
	if m := rep.unapplied(p.Require); err == nil && m != "" {
		rep.Refused = m
		err = &RefusedError{Mechanism: m}
	}
	if report != nil {
		if err != nil {
			rep.Error = err.Error()
		}
		werr := writeReport(report, rep)
		// Closed here rather than left to O_CLOEXEC, so the target can never hold it.
		if cerr := report.Close(); werr == nil {
			werr = cerr
		}
		if err == nil && werr != nil {
			return fmt.Errorf("write enforcement report: %w", werr)
		}
	}
	if err != nil {
		return err
	}
	return syscall.Exec(path, argv, env)
}

// install applies each layer in InstallAndExec's order, records what
// took effect, and returns the target's environment. Netfilter and the
// capability drop sit between Landlock and seccomp, so their calls are
// not filtered.
func install(p *Policy, env []string) (rep EnforcementReport, _ []string, err error) {
	rep = EnforcementReport{Sandboxed: true, NetNS: p.Namespaces.Network}
	if p.CPUQuota > 0 || p.MemoryLimitMB > 0 {
		rep.CgroupLimits = CgroupRequestedNotApplied
	}
	// Read back at the end whatever the outcome: Landlock and seccomp
	// can set it too, and the report states what holds, not what was asked.
	defer func() { rep.NoNewPrivs = noNewPrivsSet() }()

	if p.NoNewPrivs {
		if err := setNoNewPrivs(); err != nil {
			return rep, nil, fmt.Errorf("set PR_SET_NO_NEW_PRIVS: %w", err)
		}
	}
	if p.Namespaces.Network {
		if err := loopbackUp(); err != nil {
			return rep, nil, fmt.Errorf("bring up loopback: %w", err)
		}
		// Before Landlock, which would deny exec of this binary.
		if env, rep.Relay, err = startRelay(env); err != nil {
			return rep, nil, fmt.Errorf("start proxy relay: %w", err)
		}
	}
	// After the relay, which keeps the host's tree; before Landlock, which then rules the new one.
	if rep.PrivateRoot, err = installPrivateRoot(p, env); err != nil {
		return rep, nil, fmt.Errorf("install private root: %w", err)
	}
	if err := installLandlock(p, &rep); err != nil {
		return rep, nil, fmt.Errorf("install landlock: %w", err)
	}
	if err := installNetfilter(p); err != nil {
		return rep, nil, fmt.Errorf("install netfilter: %w", err)
	}
	rep.NetFilter = p.NetworkFilter
	// After nft, which needs CAP_NET_ADMIN; before seccomp, so no deny-list can block it.
	if err := dropCapabilities(unix.Syscall6); err != nil {
		return rep, nil, fmt.Errorf("drop capabilities: %w", err)
	}
	rep.CapsDropped = capsCleared()
	if rep.SeccompRules, err = installSeccomp(p); err != nil {
		return rep, nil, fmt.Errorf("install seccomp: %w", err)
	}
	return rep, env, nil
}

// noNewPrivsSet asks the kernel for the calling thread's flag.
func noNewPrivsSet() bool {
	v, err := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)
	return err == nil && v == 1
}

// ReportFile opens the descriptor named by ReportFDEnvVar and removes
// the variable, so the target never learns of it. Nil when the parent
// asked for no report.
func ReportFile() (*os.File, error) {
	raw, ok := os.LookupEnv(ReportFDEnvVar)
	if !ok {
		return nil, nil
	}
	if err := os.Unsetenv(ReportFDEnvVar); err != nil {
		return nil, fmt.Errorf("unset %s: %w", ReportFDEnvVar, err)
	}
	fd, err := strconv.Atoi(raw)
	// 0-2 are stdio and never the report pipe.
	if err != nil || fd < 3 {
		return nil, fmt.Errorf("%s=%q is not an inherited descriptor", ReportFDEnvVar, raw)
	}
	// Go hands ExtraFiles to the child without close-on-exec; restore it before anything can exec.
	unix.CloseOnExec(fd)
	return os.NewFile(uintptr(fd), "sandbox-report"), nil
}

// setNoNewPrivs sets PR_SET_NO_NEW_PRIVS=1 on the current OS thread.
// Once set, any execve (including the one at the end of
// InstallAndExec) cannot gain capabilities or setuid bits — the
// critical prerequisite for Landlock enforcement.
func setNoNewPrivs() error {
	// prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0).
	return unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0)
}

// installLandlock restricts filesystem access via the Landlock LSM.
// The Mounts field (when populated) is the source of truth for
// per-path read/write/exec — built directly via landlock.PathAccess
// so a mount with mode "rx" doesn't accidentally grant write, and a
// mount with mode "rw" doesn't grant exec.
//
// Legacy AllowedPaths/ReadOnlyPaths still work for callers that
// haven't migrated; both inputs are additive when both populated.
//
// Uses .BestEffort() so older kernels (5.13+) still benefit from
// partial enforcement; a kernel without Landlock silently no-ops.
//
// Landlock requires PR_SET_NO_NEW_PRIVS=1 — the library sets it for
// us if we haven't already (though we typically have via Policy.NoNewPrivs).
//
// From ABI 6 the same domain also scopes signals and abstract unix
// socket connects to the target's own domain, so it cannot reach
// lobslaw or other processes of its user that way. A policy without
// paths still gets a domain for the scopes when it sets NoNewPrivs.
// No domain handles TCP: network stays the namespace's and nft's job.
//
// Records in rep the filesystem ABI that took effect (0 when none
// did), the number of paths ruled and whether the scopes applied.
func installLandlock(p *Policy, rep *EnforcementReport) error {
	if landlockForcedOff() {
		return nil
	}
	kernel := landlockKernelABI()
	scoped := kernel >= LandlockScopesABI

	if len(p.AllowedPaths) == 0 && len(p.Mounts) == 0 {
		// A domain would set NoNewPrivs, which this policy did not ask for.
		if !scoped || !p.NoNewPrivs {
			return nil
		}
		// Every domain denies cross-directory links and renames unless a rule grants refer.
		if err := landlockScopesOnly.Restrict(landlock.PathAccess(referFS, "/")); err != nil {
			return err
		}
		rep.LandlockScoped = true
		return nil
	}

	rules := make([]landlock.Rule, 0, len(p.Mounts)+2)
	paths := 0

	for _, m := range p.Mounts {
		access := mountModeAccessFS(m)
		// BestEffort drops all of Landlock for a refer rule on ABI 1, which forbids refer anyway.
		if kernel < 2 {
			access &^= referFS
		}
		if access == 0 {
			continue
		}
		rules = append(rules, landlock.PathAccess(access, m.Path).IgnoreIfMissing())
		paths++
	}

	if len(p.AllowedPaths) > 0 {
		var roDirs, rwDirs []string
		for _, path := range p.AllowedPaths {
			if slices.Contains(p.ReadOnlyPaths, path) {
				roDirs = append(roDirs, path)
			} else {
				rwDirs = append(rwDirs, path)
			}
		}
		if len(roDirs) > 0 {
			rules = append(rules, landlock.RODirs(roDirs...).IgnoreIfMissing())
		}
		if len(rwDirs) > 0 {
			rules = append(rules, landlock.RWDirs(rwDirs...).IgnoreIfMissing())
		}
	}

	rep.LandlockRules = paths + len(p.AllowedPaths)

	cfg := landlockFS
	if scoped {
		cfg = landlockFSScoped
	}
	if err := cfg.BestEffort().Restrict(rules...); err != nil {
		return err
	}
	// BestEffort downgrades to the kernel's ABI and no-ops without one.
	if kernel > 0 {
		rep.LandlockABI = min(landlockTargetABI, kernel)
		rep.LandlockScoped = scoped
	}
	return nil
}

// landlockTargetABI is the filesystem ABI installLandlock asks for.
const landlockTargetABI = 5

const (
	referFS = landlock.AccessFSSet(llsyscall.AccessFSRefer)
	// v5FS is every filesystem right landlock.V5 handles; ioctl on devices is the last.
	v5FS           = landlock.AccessFSSet(llsyscall.AccessFSIoctlDev<<1 - 1)
	landlockScopes = landlock.ScopedSet(llsyscall.ScopeSignal | llsyscall.ScopeAbstractUnixSocket)
)

// The scopes join the filesystem ruleset rather than stack as a second
// domain: every domain denies refer beyond its own rules, which would
// undo the write mounts' grant. None of these handles TCP.
var (
	landlockFS       = landlock.MustConfig(v5FS)
	landlockFSScoped = landlock.MustConfig(v5FS, landlockScopes)
	// Handles refer only, so a rule on "/" can grant it back everywhere.
	landlockScopesOnly = landlock.MustConfig(referFS, landlockScopes)
)

// landlockKernelABI is the running kernel's Landlock ABI, 0 without one.
var landlockKernelABI = func() int {
	abi, err := llsyscall.LandlockGetABIVersion()
	if err != nil {
		return 0
	}
	return abi
}

// landlockForcedOff lets a test build stand in for a kernel without
// Landlock; production builds cannot change it (see testhooks_linux.go).
var landlockForcedOff = func() bool { return false }

// fileAccessFS is every right that means something on a file.
//
// The rest — read_dir, make_*, remove_* — describe operations on a
// directory's contents, and the kernel rejects a rule carrying them
// for anything that is not a directory. That rejection is EINVAL on
// landlock_add_rule, which fails the whole install and therefore
// every command the sandbox was asked to run.
var fileAccessFS = landlock.AccessFSSet(llsyscall.AccessFSReadFile |
	llsyscall.AccessFSWriteFile |
	llsyscall.AccessFSExecute |
	llsyscall.AccessFSTruncate)

// mountModeAccessFS turns a PolicyMount's read/write/exec triple
// into the Landlock AccessFSSet bitmask. Mirrors the higher-level
// landlock.RODirs / RWDirs helpers but lets us subset more
// precisely — e.g. read-only without exec, or write-only-no-read.
//
// Masked to the file rights when the path is not a directory. The
// device nodes are the case that matters: /dev/null is mounted rw,
// and asking for make_dir on a character device is EINVAL — "using
// directory access rights on a regular file", as the library puts
// it. One such rule fails the entire ruleset, so a policy naming a
// single file turned every shell command into
//
//	install landlock: populating ruleset for "/dev/null" ...
//
// which reads as the sandbox being broken rather than the policy
// asking for something the kernel cannot express.
func mountModeAccessFS(m PolicyMount) landlock.AccessFSSet {
	var a landlock.AccessFSSet
	if m.Read {
		a |= landlock.AccessFSSet(llsyscall.AccessFSReadFile | llsyscall.AccessFSReadDir)
	}
	if m.Exec {
		a |= landlock.AccessFSSet(llsyscall.AccessFSExecute)
	}
	if m.Write {
		// Refer: linking or renaming between directories, as package caches do, is EXDEV without it.
		a |= landlock.AccessFSSet(llsyscall.AccessFSWriteFile | llsyscall.AccessFSRefer |
			llsyscall.AccessFSRemoveDir | llsyscall.AccessFSRemoveFile |
			llsyscall.AccessFSMakeChar | llsyscall.AccessFSMakeDir |
			llsyscall.AccessFSMakeReg | llsyscall.AccessFSMakeSock |
			llsyscall.AccessFSMakeFifo | llsyscall.AccessFSMakeBlock |
			llsyscall.AccessFSMakeSym | llsyscall.AccessFSTruncate)
	}
	if !isDirectory(m.Path) {
		a &= fileAccessFS
	}
	return a
}

// isDirectory reports whether the path is a directory right now.
//
// A path that does not exist counts as one: the rule carries
// IgnoreIfMissing, so it is dropped before the kernel sees it, and
// guessing "file" here would silently narrow a directory that
// appears later.
func isDirectory(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return true
	}
	return info.IsDir()
}

// installSeccomp compiles the policy's Seccomp.Deny list into a
// BPF filter and installs it via the seccomp() syscall. Every
// denied syscall returns -EPERM (not SIGSYS) so well-behaved tools
// that check errno can degrade gracefully rather than crash.
//
// Must be installed AFTER Landlock: once seccomp loads, a future
// tightening of the deny-list could block the landlock_* syscalls
// we'd need to finish the ruleset. No-op when Seccomp.Deny is empty.
//
// Arch-unknown syscall names (e.g. "umount" on x86_64, which only
// has "umount2") are silently skipped — they can't be called by the
// target anyway, so denying them is a no-op regardless.
//
// Whenever a filter installs it also refuses clone with any CLONE_NEW*
// flag and answers clone3 with ENOSYS. unshare is on the deny-list, but
// a nested user namespace made through clone hands back a full
// capability set, which the capability drop cannot reach. clone3 takes
// its flags from a struct the filter cannot read, so it fails with
// ENOSYS and libc falls back to clone, as Docker's and Chrome's profiles do.
//
// Returns the number of syscalls the installed filter denies.
func installSeccomp(p *Policy) (int, error) {
	if !p.Seccomp.HasRules() {
		return 0, nil
	}
	names, err := filterKnownSyscalls(p.Seccomp.Deny)
	if err != nil {
		return 0, err
	}
	filter := seccomp.Filter{
		NoNewPrivs: true,
		Flag:       seccomp.FilterFlagTSync,
		Policy: seccomp.Policy{
			DefaultAction: seccomp.ActionAllow,
			Syscalls: []seccomp.SyscallGroup{
				{
					// Argument 0 holds the flags on x86_64 and arm64 alike.
					NamesWithCondtions: []seccomp.NameWithConditions{{
						Name: "clone",
						Conditions: seccomp.ArgumentConditions{
							{Argument: 0, Operation: seccomp.BitsSet, Value: cloneNamespaceFlags},
						},
					}},
					Action: seccomp.ActionErrno,
				},
				{
					Names:  []string{"clone3"},
					Action: seccomp.ActionErrno | seccomp.Action(unix.ENOSYS),
				},
				{
					Names:  names,
					Action: seccomp.ActionErrno,
				},
			},
		},
	}
	if err := seccomp.LoadFilter(filter); err != nil {
		return 0, err
	}
	return len(names) + 2, nil
}

// cloneNamespaceFlags is every CLONE_NEW* bit.
const cloneNamespaceFlags = unix.CLONE_NEWUSER | unix.CLONE_NEWNS | unix.CLONE_NEWPID |
	unix.CLONE_NEWNET | unix.CLONE_NEWUTS | unix.CLONE_NEWIPC | unix.CLONE_NEWCGROUP | unix.CLONE_NEWTIME

// filterKnownSyscalls drops entries that the seccomp library's
// per-arch syscall table doesn't recognise on the current arch.
// Without this, Policy.Seccomp.Deny can't be a superset — e.g. the
// default deny-list includes "umount" for i386 but x86_64 only has
// "umount2".
func filterKnownSyscalls(deny []string) ([]string, error) {
	info, err := arch.GetInfo("")
	if err != nil {
		return nil, fmt.Errorf("seccomp: identify current arch: %w", err)
	}
	out := make([]string, 0, len(deny))
	for _, name := range deny {
		if _, ok := info.SyscallNames[name]; ok {
			out = append(out, name)
		}
	}
	return out, nil
}

// installNetfilter applies the policy's network-filter ruleset in
// the current netns. No-op when NetworkFilter is false. Errors here
// are fatal — a configured filter that fails to install would leave
// the subprocess with unrestricted egress, defeating the policy.
//
// Note: Validate() already ensures NetworkFilter implies
// Namespaces.Network, so we know we're in the unshared netns when
// this runs.
func installNetfilter(p *Policy) error {
	if !p.NetworkFilter {
		return nil
	}
	rs := netfilter.RuleSet{
		AllowLoopback: true,
		AllowDNS:      p.NetworkAllowDNS,
		AllowCIDRs:    p.NetworkAllowCIDR,
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	return netfilter.Apply(ctx, rs)
}

// IsNoNewPrivsSet reads /proc/self/status and reports whether the
// calling process has PR_SET_NO_NEW_PRIVS=1. Used by tests.
func IsNoNewPrivsSet() (bool, error) {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return false, err
	}
	for line := range splitLines(string(data)) {
		if len(line) > 12 && line[:12] == "NoNewPrivs:\t" {
			return line[12:] == "1", nil
		}
	}
	return false, fmt.Errorf("NoNewPrivs line not found in /proc/self/status")
}

// splitLines yields each line (without trailing '\n') from s.
func splitLines(s string) func(yield func(string) bool) {
	return func(yield func(string) bool) {
		for len(s) > 0 {
			i := 0
			for i < len(s) && s[i] != '\n' {
				i++
			}
			if !yield(s[:i]) {
				return
			}
			if i < len(s) {
				s = s[i+1:]
			} else {
				s = ""
			}
		}
	}
}
