package node

import (
	"fmt"
	"maps"
	"slices"
	"strings"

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
	{sandbox.MechNoNewPrivs, func(r sandbox.CapabilityReport) bool { return r.NoNewPrivsSupported }},
	{sandbox.MechNetNS, func(r sandbox.CapabilityReport) bool { return r.NetNamespacesSupported }},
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

// requiredButUnavailable names each required mechanism the host lacks,
// in sandboxMechanisms order.
func requiredButUnavailable(r sandbox.CapabilityReport, require []string) []string {
	var missing []string
	for _, m := range sandboxMechanisms {
		if !m.available(r) && slices.Contains(require, m.name) {
			missing = append(missing, m.name)
		}
	}
	return missing
}

// applySandboxRequire installs [sandbox] require node-wide, or fails
// boot: a host that cannot apply a required mechanism would refuse
// every tool, and start-up is where that is clearest.
func (n *Node) applySandboxRequire(r sandbox.CapabilityReport) error {
	if missing := requiredButUnavailable(r, n.cfg.SandboxRequire); len(missing) > 0 {
		return fmt.Errorf("sandbox: [sandbox] require names %s, which this host (%s %s) cannot apply",
			strings.Join(missing, ", "), r.OS, r.KernelVersion)
	}
	sandbox.SetRequired(n.cfg.SandboxRequire)
	return nil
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
