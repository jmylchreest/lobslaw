package compute

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestApprovedReplayFailureGetsModelFollowup(t *testing.T) {
	for _, failure := range []string{"handler-error", "prepared-mismatch"} {
		t.Run(failure, func(t *testing.T) {
			t.Parallel()
			agent, executor, _ := gatedAgent(t)
			req := confirmRequest(t)
			tc := writeCall()
			inv, pending, err := agent.runToolCall(t.Context(), req, tc)
			if err != nil || pending == nil {
				t.Fatalf("pause: %v %v", pending, err)
			}
			dispatcher := newTestDispatcher()
			if err := dispatcher.Register("memory_write", func(context.Context, map[string]string) ([]byte, int, error) {
				return nil, 1, errors.New("delivery refused")
			}); err != nil {
				t.Fatal(err)
			}
			executor.SetBuiltins(dispatcher)
			if failure == "prepared-mismatch" {
				inv.prepared.ToolName = "changed-handler"
			}
			calls := 0
			agent.cfg.Provider = NewMockProviderFunc(func(q ChatRequest, _ int) (MockResponse, error) {
				calls++
				found := false
				for _, msg := range q.Messages {
					if msg.Role == "tool" && (strings.Contains(msg.Content, "delivery refused") || strings.Contains(msg.Content, "could not be replayed")) {
						found = true
					}
				}
				if !found {
					t.Error("model did not receive replay error")
				}
				return MockResponse{Content: "Please correct the recipient."}, nil
			})
			messages := []Message{{Role: "user", Content: "send the result"}, {Role: "assistant", ToolCalls: []ToolCall{tc}}, toolResultMessage(tc, inv)}
			ctx := WithTurnApproval(t.Context(), pending.Action, pending.Resource)
			response, err := agent.ResumeFromConfirmation(ctx, req, messages)
			if err != nil || response == nil || response.Reply != "Please correct the recipient." || calls != 1 {
				t.Fatalf("no model follow-up: %+v %v calls=%d", response, err, calls)
			}
		})
	}
}

func TestApprovedReplayToolErrorAtTaskRoundLimit(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	memorytest.ActivateConnectorProvenance(t, env.store)
	backend, err := memory.NewTaskApprovalStore(&taskTestLog{fsm: memory.NewFSM(env.store)}, env.store)
	if err != nil {
		t.Fatal(err)
	}
	created, err := backend.CreateTaskApproval(t.Context(), &pb.CreateTaskApprovalRequest{Owner: "user:alice", Actor: "user:alice"})
	if err != nil {
		t.Fatal(err)
	}
	agent, executor, _ := gatedAgent(t)
	agent.cfg.MaxToolLoops = 1
	req := confirmRequest(t)
	tc := writeCall()
	inv, pending, err := agent.runToolCall(t.Context(), req, tc)
	if err != nil || pending == nil {
		t.Fatalf("pause: %v %v", pending, err)
	}
	paused, err := PauseTask(t.Context(), backend, created.Record, req, &ProcessMessageResponse{NeedsConfirmation: true, ConfirmationReason: pending.Reason, ConfirmationAction: pending.Action, ConfirmationResource: pending.Resource, Messages: []Message{{Role: "user", Content: "send the message"}, {Role: "assistant", ToolCalls: []ToolCall{tc}}, toolResultMessage(tc, inv)}, ToolCalls: []ToolInvocation{inv}, BudgetState: req.Budget.State()})
	if err != nil {
		t.Fatal(err)
	}
	approved, err := backend.DecideTaskApproval(t.Context(), &pb.DecideTaskApprovalRequest{Id: paused.Id, Owner: paused.Owner, Revision: paused.Revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_ONCE})
	if err != nil {
		t.Fatal(err)
	}
	dispatcher := newTestDispatcher()
	if err := dispatcher.Register("memory_write", func(context.Context, map[string]string) ([]byte, int, error) {
		return nil, 1, errors.New("delivery refused")
	}); err != nil {
		t.Fatal(err)
	}
	executor.SetBuiltins(dispatcher)
	calls := 0
	agent.cfg.Provider = NewMockProviderFunc(func(q ChatRequest, _ int) (MockResponse, error) {
		calls++
		if len(q.Tools) != 0 {
			t.Error("failed replay renewed the tool round allowance")
		}
		found := false
		for _, msg := range q.Messages {
			if msg.Role == "tool" && strings.Contains(msg.Content, "delivery refused") {
				found = true
			}
		}
		if !found {
			t.Error("model did not receive replay error")
		}
		return MockResponse{Content: "Delivery was refused; please correct the recipient."}, nil
	})
	runner := TaskRunner{Backend: backend, Agent: agent, Resolve: func(context.Context, string, string) (TaskAuthority, error) {
		return TaskAuthority{Claims: &types.Claims{UserID: "alice"}, Caps: BudgetCaps{MaxToolCalls: 10}}, nil
	}}
	result, err := runner.Resume(t.Context(), &pb.ClaimTaskApprovalRequest{Id: paused.Id, Owner: paused.Owner, Actor: paused.Actor, Revision: approved.Record.Revision})
	if err != nil || calls != 1 || !strings.Contains(result.GetResult(), "Delivery was refused") {
		t.Fatalf("failed replay ended without a follow-up: %v %v calls=%d", result, err, calls)
	}
}
