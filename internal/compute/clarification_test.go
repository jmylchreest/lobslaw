package compute

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestClarificationSameTurn(t *testing.T) {
	question := ToolCall{ID: "billing", Name: askUser, Arguments: `{"question":"Which period?","options":["Monthly","Annual"]}`}
	env := newAgentEnv(t,
		MockResponse{ToolCalls: []ToolCall{{ID: "source", Name: "echo", Arguments: `{"msg":"plans"}`}}},
		MockResponse{ToolCalls: []ToolCall{question}},
		MockResponse{ToolCalls: []ToolCall{{ID: "again", Name: askUser, Arguments: question.Arguments}}},
		MockResponse{Content: "Both plans"},
	)
	registerEchoTool(t, env)
	asks := 0
	c := &turn.Clarifier{Ask: func(_ context.Context, q turn.Question) (string, error) {
		asks++
		if q.Text != "Which period?" || len(q.Options) != 2 {
			t.Fatalf("bad question: %+v", q)
		}
		return "Both please", nil
	}}
	req := ProcessMessageRequest{
		TurnID: "one", BotID: "fern", Bot: &BotProfile{ID: "fern"}, Channel: "bot",
		Claims: &types.Claims{UserID: "alice", Scope: "*"}, Message: "Compare", Clarifier: c, Budget: mkBudget(t, BudgetCaps{}),
	}
	resp, err := env.agent.RunToolCallLoop(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if asks != 1 || resp.Reply != "Both plans" || len(resp.ToolCalls) != 3 || resp.ToolCalls[2].Error == "" || resp.BudgetState.ToolCalls != 3 {
		t.Fatalf("unexpected turn: %+v", resp)
	}
	calls := env.mock.Calls()
	if !slices.ContainsFunc(calls[0].Tools, func(tool Tool) bool { return tool.Name == askUser }) {
		t.Fatal("missing tool")
	}
	if slices.ContainsFunc(calls[2].Tools, func(tool Tool) bool { return tool.Name == askUser }) {
		t.Fatal("spent question still advertised")
	}
	msgs := calls[2].Messages
	last := msgs[len(msgs)-1]
	if last.ToolCallID != "billing" || !strings.Contains(last.Content, "Both please") {
		t.Fatalf("bad result: %+v", last)
	}
}

func TestClarificationEligibility(t *testing.T) {
	c := &turn.Clarifier{Ask: func(context.Context, turn.Question) (string, error) { t.Fatal("question dispatched"); return "", nil }}
	for _, req := range []ProcessMessageRequest{
		{BotID: "a", Channel: "bot"},
		{BotID: "a", Channel: "bot", Clarifier: c, SharedConversation: true},
		{BotID: "a", Channel: "bot", Clarifier: c, IsReviewFork: true},
		{BotID: "a", Channel: "schedule", Clarifier: c},
	} {
		if canAsk(t.Context(), req) {
			t.Fatal("question offered outside private chat")
		}
	}
	if validQuestion(turn.Question{Text: " ", Options: []string{"a"}}) || validQuestion(turn.Question{Text: "Q", Options: []string{"a", " A"}}) {
		t.Fatal("invalid question accepted")
	}
}

func TestClarificationRefusesMixedBatchAndPreservesBudget(t *testing.T) {
	q := ToolCall{ID: "question", Name: askUser, Arguments: `{"question":"Which period?"}`}
	env := newAgentEnv(t,
		MockResponse{ToolCalls: []ToolCall{{ID: "premature", Name: "echo", Arguments: `{}`}, {ID: "mixed", Name: askUser, Arguments: q.Arguments}}},
		MockResponse{ToolCalls: []ToolCall{q}},
		MockResponse{ToolCalls: []ToolCall{{ID: "after", Name: "echo", Arguments: `{}`}}},
	)
	registerNoopTool(t, env, "echo")
	c := &turn.Clarifier{Ask: func(context.Context, turn.Question) (string, error) { return "Monthly", nil }}
	resp, err := env.agent.RunToolCallLoop(t.Context(), ProcessMessageRequest{
		Claims: &types.Claims{UserID: "alice", Scope: "*"}, Channel: "bot", BotID: "fern", Bot: &BotProfile{ID: "fern"}, Clarifier: c,
		Budget: mkBudget(t, BudgetCaps{MaxToolCalls: 1}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.NeedsConfirmation || !strings.Contains(resp.ConfirmationReason, "tool_calls") || len(resp.ToolCalls) != 4 {
		t.Fatalf("expected a separate budget approval: %+v", resp)
	}
	for i, want := range []string{turn.ReceiptRefused, turn.ReceiptRefused, turn.ReceiptExecuted, turn.ReceiptBudgetRequired} {
		if got := resp.ToolCalls[i].ExecutionStatus; got != want {
			t.Errorf("call %d: got %s, want %s", i, got, want)
		}
	}
}

func TestClarificationFailureStopsTurn(t *testing.T) {
	for _, fail := range []error{errors.New("answer unavailable"), context.Canceled} {
		t.Run(fail.Error(), func(t *testing.T) {
			env := newAgentEnv(t,
				MockResponse{ToolCalls: []ToolCall{{ID: "question", Name: askUser, Arguments: `{"question":"Which period?"}`}}},
				MockResponse{ToolCalls: []ToolCall{{ID: "later", Name: "echo", Arguments: `{}`}}},
			)
			registerNoopTool(t, env, "echo")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			c := &turn.Clarifier{Ask: func(wait context.Context, _ turn.Question) (string, error) {
				calls++
				if fail == context.Canceled {
					cancel()
					<-wait.Done()
					return "", wait.Err()
				}
				return "", fail
			}}
			budget := mkBudget(t, BudgetCaps{})
			_, err := env.agent.RunToolCallLoop(ctx, ProcessMessageRequest{
				Claims: &types.Claims{UserID: "alice", Scope: "*"}, Channel: "bot", BotID: "fern", Bot: &BotProfile{ID: "fern"},
				Clarifier: c, Budget: budget, Message: "Compare",
			})
			if !errors.Is(err, fail) || len(env.mock.Calls()) != 1 || budget.State().ToolCalls != 1 {
				t.Fatalf("expected terminal error %v, got %v, model calls %d, budget %+v", fail, err, len(env.mock.Calls()), budget.State())
			}
			if _, err := c.AskOnce(t.Context(), turn.Question{Text: "Again?"}); err == nil || calls != 1 || c.Available() {
				t.Fatal("failed question was available for reuse")
			}
		})
	}
}

func TestChannelClarificationRestoresBudget(t *testing.T) {
	for _, channel := range []string{"telegram", "slack"} {
		t.Run(channel, func(t *testing.T) {
			env := newAgentEnv(t,
				MockResponse{ToolCalls: []ToolCall{{ID: "billing", Name: askUser, Arguments: `{"question":"Period?"}`}}},
				MockResponse{ToolCalls: []ToolCall{{ID: "later", Name: "echo", Arguments: `{}`}}},
			)
			registerNoopTool(t, env, "echo")
			req := turn.Request{CheckpointQuestions: true, Claims: &types.Claims{UserID: "alice", Scope: "*"}, Channel: channel, ChannelID: "direct", TurnID: "original", Message: "Compare", Caps: turn.BudgetCaps{MaxToolCalls: 1}}
			paused, err := env.agent.Run(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			if paused.Question == nil || paused.NeedsConfirmation || paused.BudgetState.ToolCalls != 1 || len(env.mock.Calls()) != 1 {
				t.Fatalf("did not pause: %+v", paused)
			}
			req.Spent = paused.BudgetState
			req.Caps = turn.BudgetCaps{}
			final, err := env.agent.ResumeQuestion(t.Context(), req, paused.Messages, "Monthly", paused.QuestionCaps)
			if err != nil {
				t.Fatal(err)
			}
			if !final.NeedsConfirmation || !strings.Contains(final.ConfirmationReason, "tool_calls") {
				t.Fatalf("lost budget cap: %+v", final)
			}
			calls := env.mock.Calls()
			if len(calls) != 2 || slices.ContainsFunc(calls[1].Tools, func(tool Tool) bool { return tool.Name == askUser }) {
				t.Fatal("question was replayed or offered again")
			}
			result := calls[1].Messages[len(calls[1].Messages)-1]
			if result.ToolCallID != "billing" || result.Role != "tool" || !strings.Contains(result.Content, "Monthly") {
				t.Fatalf("bad binding: %+v", result)
			}
			if _, err = env.agent.ResumeQuestion(t.Context(), req, final.Messages, "yes", paused.QuestionCaps); err == nil {
				t.Fatal("approval accepted as a question")
			}
		})
	}
}
