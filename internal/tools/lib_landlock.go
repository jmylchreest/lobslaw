package tools

import (
	"github.com/jmylchreest/lobslaw/internal/sandbox"
)

// LandlockMounts builds a sandbox.PolicyMount slice from the active
// MountResolver. One PolicyMount per registered storage mount,
// carrying the mount root + the mode bits the operator declared.
//
// shell_command consumes the unfiltered list; skill invocations
// filter via FilterMountsForSkill so a skill can't claim more than
// it asked for in its manifest. Callers running on a node without
// any mounts get an empty slice and must decide whether to refuse
// the operation or run unsandboxed.
func LandlockMounts() []sandbox.PolicyMount {
	resolver := activeMountResolver.Load()
	if resolver == nil {
		return nil
	}
	mounts := resolver.Mounts()
	out := make([]sandbox.PolicyMount, 0, len(mounts))
	for _, m := range mounts {
		out = append(out, sandbox.PolicyMount{
			Path:  m.Root,
			Read:  m.Mode.Read,
			Write: m.Mode.Write,
			Exec:  m.Mode.Exec,
		})
	}
	return out
}

// ModeForLabel implements the skills.MountResolver interface so the
// skill invoker can validate manifests against the live mount table
// without taking a compute → skills dependency.
func (r *MountResolver) ModeForLabel(label string) (root string, read, write, exec, ok bool) {
	if r == nil {
		return "", false, false, false, false
	}
	for _, m := range r.Mounts() {
		if m.Label == label {
			return m.Root, m.Mode.Read, m.Mode.Write, m.Mode.Exec, true
		}
	}
	return "", false, false, false, false
}
