package node

import (
	"maps"
	"slices"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
)

// sandboxMechanism pairs a kernel mechanism a policy can ask for with
// the Probe field that says whether this host has it.
type sandboxMechanism struct {
	name      string
	usedBy    func(*sandbox.Policy) bool
	available func(sandbox.CapabilityReport) bool
}

var sandboxMechanisms = []sandboxMechanism{
	{
		name:      "landlock",
		usedBy:    func(p *sandbox.Policy) bool { return len(p.Mounts) > 0 || len(p.AllowedPaths) > 0 },
		available: func(r sandbox.CapabilityReport) bool { return r.LandlockSupported },
	},
	{
		name: "seccomp",
		usedBy: func(p *sandbox.Policy) bool {
			// Normalise adds the default filter to any enforcing policy, so judge the policy Apply sees.
			local := *p
			local.Normalise()
			return local.Seccomp.HasRules()
		},
		available: func(r sandbox.CapabilityReport) bool { return r.SeccompSupported },
	},
	{
		name:      "user_namespaces",
		usedBy:    func(p *sandbox.Policy) bool { return p.Namespaces.User },
		available: func(r sandbox.CapabilityReport) bool { return r.UserNamespacesSupported },
	},
}

// The mechanisms skills.buildPolicy and tools.buildShellPolicy always
// request. Their mounts are resolved per call, so one placeholder
// stands in for them.
var (
	skillPolicyShape = &sandbox.Policy{
		Namespaces: sandbox.NamespaceSet{User: true, PID: true, IPC: true, UTS: true},
		NoNewPrivs: true,
		Mounts:     []sandbox.PolicyMount{{Path: "/tmp", Read: true, Write: true}},
	}
	shellPolicyShape = &sandbox.Policy{
		NoNewPrivs: true,
		Mounts:     []sandbox.PolicyMount{{Path: "/tmp", Read: true, Write: true}},
	}
)

// missingSandboxMechanisms names each mechanism some policy uses that
// the host lacks, in sandboxMechanisms order.
func missingSandboxMechanisms(r sandbox.CapabilityReport, policies []*sandbox.Policy) []string {
	var missing []string
	for _, m := range sandboxMechanisms {
		if !m.available(r) && slices.ContainsFunc(policies, m.usedBy) {
			missing = append(missing, m.name)
		}
	}
	return missing
}

// warnSandboxGaps logs once at boot when tool policies ask for more
// than the host can enforce. Landlock degrades to nothing without a
// word, so start-up is the only place an operator hears about it.
func (n *Node) warnSandboxGaps(r sandbox.CapabilityReport, operator map[string]*sandbox.Policy) {
	policies := slices.Collect(maps.Values(operator))
	if n.skillAdapter != nil {
		policies = append(policies, skillPolicyShape)
	}
	if _, ok := n.toolRegistry.Get("shell_command"); ok {
		policies = append(policies, shellPolicyShape)
	}
	missing := missingSandboxMechanisms(r, policies)
	if len(missing) == 0 {
		return
	}
	n.log.Warn("sandbox: this host lacks mechanisms that tool policies use; those tools run without them or fail to start",
		"missing", missing, "os", r.OS, "kernel", r.KernelVersion)
}
