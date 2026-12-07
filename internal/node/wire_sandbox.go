package node

import (
	"maps"
	"slices"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
)

// sandboxMechanisms pairs each mechanism a policy can ask for with the
// Probe field that says whether this host has it.
var sandboxMechanisms = []struct {
	name      string
	available func(sandbox.CapabilityReport) bool
}{
	{sandbox.MechLandlock, func(r sandbox.CapabilityReport) bool { return r.LandlockSupported }},
	{sandbox.MechSeccomp, func(r sandbox.CapabilityReport) bool { return r.SeccompSupported }},
	{sandbox.MechUserNS, func(r sandbox.CapabilityReport) bool { return r.UserNamespacesSupported }},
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
		if !m.available(r) && slices.ContainsFunc(policies, func(p *sandbox.Policy) bool { return p.Requests(m.name) }) {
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
