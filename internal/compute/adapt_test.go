package compute

import (
	"context"
	"errors"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/lifecycle"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestAdaptNilIsNil(t *testing.T) {
	t.Parallel()
	if Adapt(nil) != nil {
		t.Fatal("Adapt(nil) must stay nil so a compute-less node can still bind HTTP")
	}
}

func TestAgentImplementsRunner(t *testing.T) {
	t.Parallel()
	agent, err := NewAgent(AgentConfig{
		Provider: NewMockProvider(MockResponse{Content: "hello"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	var runner turn.Runner = agent
	resp, err := runner.Run(context.Background(), turn.Request{
		Message: "hi",
		Claims:  &types.Claims{UserID: "alice"},
		TurnID:  "t1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp == nil || resp.Reply != "hello" {
		t.Fatalf("reply = %+v", resp)
	}
}

type panicProvider struct{}

func (panicProvider) Chat(context.Context, ChatRequest) (*ChatResponse, error) { panic("provider bug") }

// A panic inside the agent fails one turn with an error the channel already knows how to report.
func TestAgentRunnerTurnsPanicIntoError(t *testing.T) {
	t.Parallel()
	agent, err := NewAgent(AgentConfig{Provider: panicProvider{}, Logger: quietLog()})
	if err != nil {
		t.Fatal(err)
	}
	req := turn.Request{Message: "hi", Claims: &types.Claims{UserID: "alice"}, TurnID: "t1"}
	if _, err := agent.Run(context.Background(), req); !errors.Is(err, lifecycle.ErrPanic) {
		t.Fatalf("Run = %v, want ErrPanic", err)
	}
	if _, err := agent.Resume(context.Background(), req, []turn.Message{{Role: "user", Content: "hi"}}); !errors.Is(err, lifecycle.ErrPanic) {
		t.Fatalf("Resume = %v, want ErrPanic", err)
	}
}
