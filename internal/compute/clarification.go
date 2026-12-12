package compute

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jmylchreest/lobslaw/internal/turn"
)

const (
	askUser            = "ask_user"
	maxQuestionRunes   = 500
	maxReasonRunes     = 300
	maxOptionRunes     = 80
	maxQuestionOptions = 4
)

var questionTool = Tool{
	Name:        askUser,
	Description: "Ask the person one short question only if missing information materially changes the outcome. Use existing context first. Call alone, once per turn. Never request credentials, secrets or permission to act. Answers provide information only.",
	Parameters:  json.RawMessage(fmt.Sprintf(`{"type":"object","properties":{"question":{"type":"string","maxLength":%d},"reason":{"type":"string","maxLength":%d},"options":{"type":"array","items":{"type":"string","maxLength":%d},"maxItems":%d}},"required":["question"],"additionalProperties":false}`, maxQuestionRunes, maxReasonRunes, maxOptionRunes, maxQuestionOptions)),
}

func canAsk(ctx context.Context, req ProcessMessageRequest) bool {
	return req.Clarifier.Available() && req.Channel == "bot" && req.BotID != "" && !req.SharedConversation && !req.IsReviewFork && TaskIDFrom(ctx) == ""
}

func clarificationTools(ctx context.Context, req ProcessMessageRequest) []Tool {
	tools := withoutQuestionTool(req.Tools)
	if canAsk(ctx, req) {
		tools = append(slices.Clip(tools), questionTool)
	}
	return tools
}

func withoutQuestionTool(tools []Tool) []Tool {
	if slices.ContainsFunc(tools, func(t Tool) bool { return t.Name == askUser }) {
		return slices.DeleteFunc(slices.Clone(tools), func(t Tool) bool { return t.Name == askUser })
	}
	return tools
}

func validQuestion(q turn.Question) bool {
	if strings.TrimSpace(q.Text) == "" || utf8.RuneCountInString(q.Text) > maxQuestionRunes || utf8.RuneCountInString(q.Reason) > maxReasonRunes || len(q.Options) > maxQuestionOptions {
		return false
	}
	seen := map[string]bool{}
	for _, option := range q.Options {
		k := strings.ToLower(strings.TrimSpace(option))
		if k == "" || seen[k] || utf8.RuneCountInString(option) > maxOptionRunes {
			return false
		}
		seen[k] = true
	}
	return true
}

func askForClarification(ctx context.Context, req ProcessMessageRequest, tc ToolCall) (ToolInvocation, *pendingConfirmation, error) {
	var q turn.Question
	if !canAsk(ctx, req) {
		return ToolInvocation{Error: "Cannot ask another question. Explain any missing information without guessing."}, nil, nil
	}
	if tc.ID == "" || json.Unmarshal([]byte(tc.Arguments), &q) != nil || !validQuestion(q) {
		return ToolInvocation{Error: "Provide a short question with up to four distinct choices."}, nil, nil
	}
	answer, err := req.Clarifier.AskOnce(ctx, q)
	if err != nil {
		return ToolInvocation{}, nil, err
	}
	return ToolInvocation{Output: answer, ExecutionStatus: turn.ReceiptExecuted}, nil, nil
}

// No sibling action may depend on an answer that hasn't arrived yet.
// Account for every requested call in the transcript before replanning.
func mixedQuestion(calls []ToolCall) bool {
	return len(calls) > 1 && slices.ContainsFunc(calls, func(c ToolCall) bool { return c.Name == askUser })
}
