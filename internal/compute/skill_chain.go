package compute

import (
	"context"
	"fmt"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

// SkillDispatcherChain composes multiple SkillDispatcher
// implementations so skills + MCP tools (and any future dispatcher
// families) can coexist. First match wins on Has; Invoke routes to
// whichever dispatcher claimed the name.
//
// Nil dispatchers in the slice are tolerated (skipped). Empty
// chain → no skill dispatch at all, agent falls through to the
// Executor for every tool call.
type SkillDispatcherChain struct {
	dispatchers []SkillDispatcher
}

// NewSkillDispatcherChain returns a chain that tries dispatchers
// left-to-right. Pass the most-specific (e.g. local skills) first
// so generic fallbacks (e.g. MCP) come after.
func NewSkillDispatcherChain(dispatchers ...SkillDispatcher) *SkillDispatcherChain {
	return &SkillDispatcherChain{dispatchers: dispatchers}
}

// Has reports whether ANY chained dispatcher claims the name.
func (c *SkillDispatcherChain) Has(name string) bool {
	for _, d := range c.dispatchers {
		if d == nil {
			continue
		}
		if d.Has(name) {
			return true
		}
	}
	return false
}

// Target returns the dispatcher that claims name, or nil, so a caller can check and run the same one.
func (c *SkillDispatcherChain) Target(name string) SkillDispatcher {
	for _, d := range c.dispatchers {
		if d != nil && d.Has(name) {
			return d
		}
	}
	return nil
}

// operatorReader is a dispatcher that knows which of its tools the operator declared read-only.
// The binding names the exact entry checked, for Invoke to hold the call to.
type operatorReader interface {
	OperatorRead(name string) (binding any, read bool)
}

// riskReader reports a dispatcher's live tier for name, which can rise after the registry copy was taken,
// with a binding to the entry it read so the call can refuse any other.
type riskReader interface {
	RiskTier(name string) (tier types.RiskTier, binding any, ok bool)
}

// Invoke routes to the first dispatcher that claims name. If none
// claim, returns a descriptive error — the agent treats this the
// same as any other skill-invocation failure.
func (c *SkillDispatcherChain) Invoke(ctx context.Context, req SkillInvokeRequest) (*SkillInvokeResult, error) {
	for _, d := range c.dispatchers {
		if d == nil {
			continue
		}
		if d.Has(req.Name) {
			return d.Invoke(ctx, req)
		}
	}
	return nil, fmt.Errorf("skill chain: no dispatcher claims %q", req.Name)
}
