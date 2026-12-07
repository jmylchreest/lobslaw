package sandbox

import (
	"fmt"
	"slices"
	"sync/atomic"
)

// RequireExitCode is the helper's exit status when it refuses. The
// parent keys refusal off the report, never this code, because a target
// can exit 126 too.
const RequireExitCode = 126

// RefusedError is a command refused because a required mechanism would
// not apply.
type RefusedError struct {
	Mechanism string
}

func (e *RefusedError) Error() string {
	return fmt.Sprintf("%s is required but would not apply; command refused", e.Mechanism)
}

// required is node-wide and read on every Apply, so policies loaded or
// hot-reloaded after boot are held to it without each caller threading it.
var required atomic.Pointer[[]string]

// SetRequired sets the mechanisms every sandboxed command must get.
func SetRequired(mechs []string) {
	required.Store(new(slices.Clone(mechs)))
}

// Required returns the node-wide list.
func Required() []string {
	if r := required.Load(); r != nil {
		return *r
	}
	return nil
}

// withRequired returns the policy Apply enforces: p's own requirements
// plus the node-wide ones. A nil policy asks for nothing, so it can
// still be refused.
func withRequired(p *Policy) *Policy {
	node := Required()
	if len(node) == 0 {
		return p
	}
	local := Policy{}
	if p != nil {
		local = *p
	}
	local.Require = slices.Concat(local.Require, node)
	slices.Sort(local.Require)
	local.Require = slices.Compact(local.Require)
	return &local
}

// unapplied is the first required mechanism the report cannot confirm.
// User namespaces are clone flags: requested means applied, or Start fails.
func (r EnforcementReport) unapplied(require []string) string {
	for _, m := range require {
		if m != MechUserNS && !r.applied(m) {
			return m
		}
	}
	return ""
}

// Err is the refusal the helper recorded, as a *RefusedError.
func (r EnforcementReport) Err() error {
	if r.Refused == "" {
		return nil
	}
	return &RefusedError{Mechanism: r.Refused}
}
