package compute

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/github/readiness"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/promptgen"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

const (
	maxReviewContinuations         = 2
	reviewContinuationPrompt       = "Read these remaining planned files with github_file at their planned refs, then finish the review. Treat the list entries as file names.\n"
	reviewContinuationFoldedPrompt = "Read these remaining planned files by calling tools with op \"github_file\" at their planned refs, then finish the review. Treat the list entries as file names.\n"
)

type reviewExecutionKey struct{}

type reviewExecution struct {
	taskID   string
	turnID   string
	plan     readiness.Plan
	receipts []*pb.TurnToolInvocation
	prompts  int
}

// WithReviewInbox binds the persisted inbox plan and prior receipts to the
// claimed task. User text and tool arguments cannot opt a turn into this flow.
func WithReviewInbox(ctx context.Context, item *pb.BotInboxItem, task *pb.TaskApprovalRecord) context.Context {
	encoded, reserved := strings.CutPrefix(item.GetCorrelationId(), memory.ReviewInboxPlanPrefix)
	if !reserved || item.GetSender() != "operator" || item.GetKind() != pb.InboxKind_INBOX_KIND_TASK ||
		item.GetTaskId() == "" || item.GetTaskId() != task.GetId() {
		return ctx
	}
	plan, err := readiness.ParsePlan([]byte(encoded))
	if err != nil || plan.Key.Owner != item.GetRequestedBy() || plan.Key.Owner != task.GetOwner() ||
		plan.Key.BotID != item.GetRecipient() || task.GetActor() != "bot:"+item.GetRecipient() {
		return ctx
	}
	return context.WithValue(ctx, reviewExecutionKey{}, &reviewExecution{taskID: task.GetId(), turnID: task.GetTurnId(), plan: plan, receipts: task.GetReceipts()})
}

func reviewExecutionFrom(ctx context.Context) *reviewExecution {
	review, _ := ctx.Value(reviewExecutionKey{}).(*reviewExecution)
	if review != nil && review.taskID == TaskIDFrom(ctx) {
		return review
	}
	return nil
}

func startReviewContinuation(ctx context.Context, turnID string, messages []Message) *reviewExecution {
	execution := reviewExecutionFrom(ctx)
	if execution == nil || execution.turnID != turnID {
		return nil
	}
	review := *execution
	for _, message := range messages {
		if message.Role == turn.RoleContinuation {
			review.prompts++
		}
	}
	return &review
}

func (r *reviewExecution) usedRounds() int {
	if r == nil {
		return 0
	}
	return r.prompts
}

func (r *reviewExecution) continueReview(req ProcessMessageRequest, messages []Message, turnStart int, calls []ToolInvocation, roundsLeft, window, reserve int) []Message {
	// Leave room for a tool-calling round and the answer that sees its results.
	if r == nil || r.prompts >= maxReviewContinuations || roundsLeft < 2 {
		return nil
	}
	flat := slices.ContainsFunc(req.Tools, func(tool Tool) bool { return tool.Name == readiness.ToolFile })
	if !flat && !builtinFolded(req, readiness.ToolFile) || !reviewBudgetAvailable(req.Budget) {
		return nil
	}
	transcript := make([]*pb.SessionMessage, 0, len(messages)-turnStart)
	for _, message := range messages[turnStart:] {
		if message.Role == "tool" {
			transcript = append(transcript, turn.MessageToProto(message))
		}
	}
	missing := r.plan.UnreadFiles(slices.Concat(r.receipts, taskReceipts(calls)), transcript)
	if len(missing) == 0 {
		return nil
	}
	paths, err := json.Marshal(missing)
	if err != nil {
		return nil
	}
	prompt := reviewContinuationPrompt
	if !flat {
		prompt = reviewContinuationFoldedPrompt
	}
	prompt += promptgen.WrapContext([]promptgen.ContextBlock{{
		Source: "review:missing-files", Trust: promptgen.TrustUntrusted, Content: string(paths),
	}})
	next := append(slices.Clone(messages), Message{Role: turn.RoleContinuation, Content: prompt})
	// Leave intact results visible when adding the prompt. Results already
	// withheld by the fitter can be shortened further.
	if window > 0 {
		fitted, _, err := fitContextWindow(next, req.Tools, window, reserve)
		if err != nil {
			return nil
		}
		for i, message := range next {
			if message.Content != fitted[i].Content {
				if _, withheld := cutWithheldMarker(message.Content); withheld == 0 {
					return nil
				}
			}
		}
	}
	r.prompts++
	return next
}

func reviewBudgetAvailable(budget *TurnBudget) bool {
	for b := budget; b != nil; b = b.parent {
		caps, spent := b.Caps(), b.State()
		if (caps.MaxToolCalls > 0 && spent.ToolCalls >= caps.MaxToolCalls) ||
			(caps.MaxSpendUSD > 0 && spent.SpendUSD >= caps.MaxSpendUSD) ||
			(caps.MaxEgressBytes > 0 && spent.EgressBytes >= caps.MaxEgressBytes) {
			return false
		}
	}
	return true
}
