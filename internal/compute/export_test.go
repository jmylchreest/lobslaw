package compute

import "context"

// WithSkillAccessForTest exposes the skill gate that skill_view consults.
func WithSkillAccessForTest(ctx context.Context, a *Agent, req ProcessMessageRequest) context.Context {
	return a.withSkillAccess(ctx, req)
}
