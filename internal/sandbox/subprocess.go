package sandbox

import (
	"errors"
	"path/filepath"
	"slices"
)

// ErrUnsupportedPlatform is returned by Apply where the kernel
// mechanisms a policy asks for do not exist; callers on every platform
// can test for it.
var ErrUnsupportedPlatform = errors.New("sandbox namespace support is Linux-only")

// SubprocessPolicy is the base confinement for a spawned skill or MCP
// server. Callers add their own mounts to what Build returns.
type SubprocessPolicy struct {
	// ExecDirs get read and execute, in order; relative entries are skipped.
	ExecDirs []string
	// Isolated adds a network namespace with nftables egress filtering.
	Isolated bool
	AllowDNS bool
	// HostNamespaces keeps a non-isolated process in the caller's
	// namespaces, so it still starts where user namespaces are blocked.
	HostNamespaces bool
}

// Build returns the policy: user, PID, IPC and UTS namespaces (unless
// HostNamespaces and not Isolated), NoNewPrivs, ExecDirs rx and /tmp rw.
func (s SubprocessPolicy) Build() *Policy {
	p := &Policy{NoNewPrivs: true}
	if s.Isolated || !s.HostNamespaces {
		p.Namespaces = NamespaceSet{User: true, PID: true, IPC: true, UTS: true}
	}
	if s.Isolated {
		p.Namespaces.Network = true
		p.NetworkFilter = true
		p.NetworkAllowDNS = s.AllowDNS
	}
	for _, dir := range s.ExecDirs {
		if filepath.IsAbs(dir) {
			p.Mounts = append(p.Mounts, PolicyMount{Path: dir, Read: true, Exec: true})
		}
	}
	p.Mounts = append(p.Mounts, PolicyMount{Path: "/tmp", Read: true, Write: true})
	return p
}

// Extend composes an operator's policy.d entry onto p, a spawner's own
// policy. Grants, namespaces and network rules add, syscall denials
// supplement the baseline, and controls the helper cannot apply are
// refused rather than ignored. EnvWhitelist is the spawner's to apply.
func (p *Policy) Extend(op *Policy) (*Policy, error) {
	if op.CPUQuota != 0 || op.MemoryLimitMB != 0 || len(op.DangerousCmdsDeny) > 0 {
		return nil, errors.New("CPU, memory and command deny controls are not supported by this sandbox")
	}
	out := *p
	out.AllowedPaths = slices.Concat(p.AllowedPaths, op.AllowedPaths)
	out.ReadOnlyPaths = slices.Concat(p.ReadOnlyPaths, op.ReadOnlyPaths)
	out.Mounts = slices.Concat(p.Mounts, op.Mounts)
	out.NoNewPrivs = p.NoNewPrivs || op.NoNewPrivs
	out.Namespaces = NamespaceSet{
		User:    p.Namespaces.User || op.Namespaces.User,
		Mount:   p.Namespaces.Mount || op.Namespaces.Mount,
		PID:     p.Namespaces.PID || op.Namespaces.PID,
		Network: p.Namespaces.Network || op.Namespaces.Network,
		UTS:     p.Namespaces.UTS || op.Namespaces.UTS,
		IPC:     p.Namespaces.IPC || op.Namespaces.IPC,
	}
	out.NetworkFilter = p.NetworkFilter || op.NetworkFilter
	out.NetworkAllowDNS = p.NetworkAllowDNS || op.NetworkAllowDNS
	out.NetworkAllowCIDR = slices.Concat(p.NetworkAllowCIDR, op.NetworkAllowCIDR)
	if !out.NetworkFilter && (len(out.NetworkAllowCIDR) > 0 || out.NetworkAllowDNS) {
		return nil, errors.New("network allow rules require NetworkFilter enforcement")
	}
	base := p.Seccomp.Deny
	if !p.Seccomp.HasRules() {
		base = DefaultSeccompPolicy.Deny
	}
	// Operator denials supplement the baseline, never disable it.
	out.Seccomp = SeccompPolicy{Deny: slices.Concat(base, op.Seccomp.Deny)}
	return &out, nil
}
