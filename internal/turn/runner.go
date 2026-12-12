package turn

import "context"

// Runner starts and resumes a turn. Channels depend on this and
// nothing in internal/compute, so a local agent and a remote
// backend are two implementations rather than two call shapes.
type Runner interface {
	Run(ctx context.Context, req Request) (*Response, error)
	Resume(ctx context.Context, req Request, prior []Message) (*Response, error)
}

// QuestionRunner is implemented only by a local runner that can restore a
// paused tool call without granting approval or relaxing its budget.
type QuestionRunner interface {
	Runner
	ResumeQuestion(ctx context.Context, req Request, prior []Message, answer string, savedCaps BudgetCaps) (*Response, error)
}
