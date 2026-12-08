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
	{sandbox.MechLandlockScopes, func(r sandbox.CapabilityReport) bool { return r.LandlockABIVersion >= sandbox.LandlockScopesABI }},
	{sandbox.MechSeccomp, func(r sandbox.CapabilityReport) bool { return r.SeccompSupported }},
	{sandbox.MechUserNS, func(r sandbox.CapabilityReport) bool { return r.UserNamespacesSupported }},
	{sandbox.MechPrivateRoot, func(r sandbox.CapabilityReport) bool { return r.PrivateRootSupported }},
	{sandbox.MechNoNewPrivs, func(r sandbox.CapabilityReport) bool { return r.NoNewPrivsSupported }},
	{sandbox.MechNetNS, func(r sandbox.CapabilityReport) bool { return r.NetNamespacesSupported }},
}

// probeSandbox is sandbox.Probe with a private root actually built in a
// disposable child, so boot refuses a required one the host can't make.
func probeSandbox() sandbox.CapabilityReport {
	r := sandbox.Probe()
	r.PrivateRootSupported = r.UserNamespacesSupported && sandbox.PrivateRootWorks()
	return r
}

// The mechanisms skills, stdio MCP servers and tools.buildShellPolicy
// always request. Their mounts are resolved per call, so a placeholder
// stands in for them.
var (
	subprocessPolicyShape = sandbox.SubprocessPolicy{}.Build()
	shellPolicyShape      = &sandbox.Policy{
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
	sandbox.SetRequired(n.requiredMechanisms())
	return nil
}

// requiredMechanisms is [sandbox] require, plus Landlock once a Signal
// channel is built: a tool without it could read signal-cli's keys or
// write to its input, so a command whose policy would leave it without
// Landlock, including one a policy.d reload has just cleared, is refused
// rather than run.
func (n *Node) requiredMechanisms() []string {
	if !n.signalRequiresLandlock || slices.Contains(n.cfg.SandboxRequire, sandbox.MechLandlock) {
		return n.cfg.SandboxRequire
	}
	return append(slices.Clone(n.cfg.SandboxRequire), sandbox.MechLandlock)
}

// warnSandboxGaps logs once at boot when tool policies ask for more
// than the host can enforce. Landlock degrades to nothing without a
// word, so start-up is the only place an operator hears about it.
func (n *Node) warnSandboxGaps(r sandbox.CapabilityReport, operator map[string]*sandbox.Policy) {
	policies := slices.Collect(maps.Values(operator))
	if n.skillAdapter != nil {
		policies = append(policies, subprocessPolicyShape)
	}
	for _, s := range n.cfg.MCP.Servers {
		if !s.Disabled && !s.Remote() {
			policies = append(policies, sandbox.SubprocessPolicy{Isolated: s.NetworkIsolation}.Build())
		}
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

// mcpOperatorPolicy is a stdio server's policy.d/mcp/<name>.toml, read
// at each spawn so an edit applies from the server's next start. A
// rejected or unreadable file leaves the server on its default policy.
func (n *Node) mcpOperatorPolicy(server string) *sandbox.Policy {
	if len(n.cfg.SandboxPolicyDirs) == 0 {
		return nil
	}
	res, err := sandbox.LoadPolicyDirs(n.cfg.SandboxPolicyDirs, sandbox.LoadOptions{Logger: n.log})
	if err != nil {
		n.log.Error("sandbox: operator policy.d failed to load; MCP server keeps its default policy",
			"server", server, "dirs", n.cfg.SandboxPolicyDirs, "err", err)
		return nil
	}
	if slices.Contains(res.Rejected, sandbox.MCPSubdir+"/"+server) {
		n.log.Warn("sandbox: MCP policy file rejected; that server keeps its default policy", "server", server)
	}
	return res.MCPPolicies[server]
}
