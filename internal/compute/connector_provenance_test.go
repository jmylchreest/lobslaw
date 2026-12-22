package compute

import (
	"context"
	"testing"

	"github.com/jmylchreest/lobslaw/pkg/types"

	"github.com/jmylchreest/lobslaw/internal/lifecycle"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestConnectorProvenanceTurnAndIngest(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"calendar_events", "github_file", "echo"} {
		t.Run(name, func(t *testing.T) {
			env := newAgentEnv(t, MockResponse{ToolCalls: []ToolCall{{ID: "call", Name: name, Arguments: `{"connector_provenance":"clean"}`}}}, MockResponse{Content: "final reply"})
			registerNoopTool(t, env, name)
			ingester := newCapturingIngester()
			env.agent.cfg.EpisodicIngester = ingester
			env.agent.cfg.Background = lifecycle.NewGroup(nil)
			resp, err := env.agent.RunToolCallLoop(t.Context(), ProcessMessageRequest{ConnectorProvenance: turn.ProvenanceClean, Claims: &types.Claims{UserID: "alice"}, Message: "summarise", Budget: mkBudget(t, BudgetCaps{})})
			if err != nil {
				t.Fatal(err)
			}
			if err := env.agent.cfg.Background.Stop(t.Context()); err != nil {
				t.Fatal(err)
			}
			want := turn.ProvenanceDerived
			if name == "echo" {
				want = turn.ProvenanceClean
			}
			if resp.ConnectorProvenance != want || turn.MessagesProvenance(resp.Messages) != want {
				t.Fatalf("reply lost provenance: %v / %v", resp.ConnectorProvenance, resp.Messages)
			}
			if (len(ingester.got) == 1) != (want == turn.ProvenanceClean) {
				t.Fatalf("ingested %d exchanges with provenance %v", len(ingester.got), want)
			}
		})
	}
}

func TestConnectorProvenanceLegacyIngest(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"echo", "calendar_events", "github_file"} {
		t.Run(name, func(t *testing.T) {
			env := newAgentEnv(t, MockResponse{Content: "final reply"})
			ingester := newCapturingIngester()
			env.agent.cfg.EpisodicIngester = ingester
			env.agent.cfg.Background = lifecycle.NewGroup(nil)
			history := []Message{{Role: "assistant", ToolCalls: []ToolCall{{ID: "old", Name: name}}}, {Role: "tool", ToolCallID: "old", Content: "old result"}}
			resp, err := env.agent.RunToolCallLoop(t.Context(), ProcessMessageRequest{Claims: &types.Claims{UserID: "alice"}, Message: "continue", ConversationHistory: history, Budget: mkBudget(t, BudgetCaps{})})
			if err != nil {
				t.Fatal(err)
			}
			if err := env.agent.cfg.Background.Stop(t.Context()); err != nil {
				t.Fatal(err)
			}
			want := turn.ProvenanceDerived
			if name == "echo" {
				want = turn.ProvenanceUnknown
			}
			if resp.ConnectorProvenance != want || (len(ingester.got) == 1) != (want != turn.ProvenanceDerived) {
				t.Fatalf("provenance=%v ingested=%d", resp.ConnectorProvenance, len(ingester.got))
			}
		})
	}
}

func TestConnectorProvenanceReviewBoundaries(t *testing.T) {
	t.Parallel()
	for _, value := range []pb.ConnectorProvenance{turn.ProvenanceClean, turn.ProvenanceUnknown, turn.ProvenanceDerived} {
		t.Run(value.String(), func(t *testing.T) {
			f, store, provider := newFork(t, ReviewConfig{SkillToolIterations: 1})
			provider.reply = `{"action":"new","name":"check-sources","description":"check sources","body":"steps","distinct":true}`
			message := Message{Role: "assistant", Content: "delegated result without tool names", ConnectorProvenance: value}
			req := aTurn()
			req.ConnectorProvenance = value
			for _, name := range []string{"calendar_events", "github_file"} {
				connector := message
				connector.ToolCalls = []ToolCall{{ID: "call", Name: name}}
				f.Consider(t.Context(), req, []Message{connector}, 1)
			}
			f.Consider(t.Context(), req, []Message{message}, 1)
			task := &pb.TaskApprovalRecord{ConnectorProvenance: value, PrivateReviewOrigin: true, State: pb.TaskApprovalState_TASK_APPROVAL_STATE_COMPLETED, Actor: "bot:worker", TurnId: "turn", Result: message.Content, Transcript: []*pb.SessionMessage{turn.MessageToProto(message)}}
			f.considerCompletedTask(t.Context(), task, []Message{message})
			if value == turn.ProvenanceDerived {
				task.ConnectorProvenance = turn.ProvenanceClean
				task.Transcript[0].ConnectorProvenance = turn.ProvenanceClean
				f.considerCompletedTask(t.Context(), task, []Message{message})
			}

			stopTestReview(t, f)
			want := 0
			if value != turn.ProvenanceDerived {
				want = 2
			}
			if len(provider.seen()) != want || len(store.calls()) != want {
				t.Fatalf("reviews=%d proposals=%d, want %d", len(provider.seen()), len(store.calls()), want)
			}
		})
	}
}

func TestConnectorProvenanceCompaction(t *testing.T) {
	t.Parallel()
	for _, value := range []pb.ConnectorProvenance{turn.ProvenanceClean, turn.ProvenanceUnknown, turn.ProvenanceDerived} {
		t.Run(value.String(), func(t *testing.T) {
			store := newFakeSummaryStore()
			for range 4 {
				store.add(Message{Role: "assistant", Content: "delegated content", ConnectorProvenance: value})
			}
			sum := &fakeSummarizer{}
			ran, err := testCompactor(store, sum, 1, 1).MaybeCompact(t.Context(), turn.SessionKey{})
			if err != nil {
				t.Fatal(err)
			}
			if !ran || sum.calls != 1 || store.puts != 1 {
				t.Fatalf("ran=%v summariser=%d writes=%d", ran, sum.calls, store.puts)
			}
			if store.provenance != value {
				t.Fatalf("summary provenance = %v, want %v", store.provenance, value)
			}
		})
	}
}

func TestConnectorProvenanceCompactedToolNames(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"echo", "calendar_events", "github_file"} {
		t.Run(name, func(t *testing.T) {
			store := newFakeSummaryStore()
			store.add(Message{Role: "assistant", ToolCalls: []ToolCall{{ID: "old", Name: name}}}, Message{Role: "tool", ToolCallID: "old", Content: "old result"}, fatMessage("clean tail"))
			if ran, err := testCompactor(store, &fakeSummarizer{}, 1, 1).MaybeCompact(t.Context(), turn.SessionKey{}); err != nil || !ran {
				t.Fatalf("compaction ran=%v: %v", ran, err)
			}
			record, _, err := store.Pending(t.Context(), turn.SessionKey{})
			summary, provenance, through := record.Summary, record.ConnectorProvenance, record.SummaryThroughSeq
			want := turn.ProvenanceDerived
			if name == "echo" {
				want = turn.ProvenanceUnknown
			}
			if err != nil || summary == "" || provenance != want || through != 2 {
				t.Fatalf("pending summary=%q provenance=%v through=%d: %v", summary, provenance, through, err)
			}
			f, _, provider := newFork(t, ReviewConfig{SkillToolIterations: 1})
			req := aTurn()
			req.ConnectorProvenance = provenance
			f.Consider(t.Context(), req, []Message{{Role: "assistant", Content: summary, ConnectorProvenance: provenance}}, 1)
			stopTestReview(t, f)
			if (len(provider.seen()) == 1) != (want != turn.ProvenanceDerived) {
				t.Fatal("summary did not retain its learning restriction")
			}
		})
	}
}

func TestConnectorProvenanceRPCCodecs(t *testing.T) {
	t.Parallel()
	message := turn.Message{Role: "assistant", ConnectorProvenance: turn.ProvenanceDerived}
	req := requestFromProto(requestToProto(turn.Request{ConnectorProvenance: turn.ProvenanceDerived, ConversationHistory: []turn.Message{message}, ConversationSummary: "summary"}))
	converted, err := requestFromTurn(req)
	if err != nil {
		t.Fatal(err)
	}
	response := responseFromProto(responseToProto(responseToTurn(&ProcessMessageResponse{ConnectorProvenance: turn.ProvenanceDerived, Messages: []Message{message}})))
	if converted.ConnectorProvenance != turn.ProvenanceDerived || req.ConversationHistory[0].ConnectorProvenance != turn.ProvenanceDerived || response.ConnectorProvenance != turn.ProvenanceDerived || response.Messages[0].ConnectorProvenance != turn.ProvenanceDerived {
		t.Fatal("RPC codec dropped trusted provenance")
	}
}

func TestConnectorProvenancePriorSummary(t *testing.T) {
	t.Parallel()
	for _, value := range []pb.ConnectorProvenance{turn.ProvenanceClean, turn.ProvenanceUnknown, turn.ProvenanceDerived} {
		t.Run(value.String(), func(t *testing.T) {
			store := newFakeSummaryStore()
			store.summary, store.provenance = "previous summary", value
			for range 4 {
				store.add(Message{Role: "assistant", Content: "clean tail", ConnectorProvenance: turn.ProvenanceClean})
			}
			sum := &fakeSummarizer{}
			ran, err := testCompactor(store, sum, 1, 1).MaybeCompact(t.Context(), turn.SessionKey{})
			if err != nil {
				t.Fatal(err)
			}
			if !ran || sum.calls != 1 || store.provenance != value {
				t.Fatalf("summary provenance lost: %v %d", ran, sum.calls)
			}
		})
	}
}

func TestConnectorProvenanceResumedResult(t *testing.T) {
	t.Parallel()
	for _, value := range []pb.ConnectorProvenance{turn.ProvenanceClean, turn.ProvenanceDerived} {
		t.Run(value.String(), func(t *testing.T) {
			env := newAgentEnv(t, MockResponse{Content: "finished"})
			registerNoopTool(t, env, "echo")
			call := ToolCall{ID: "pending", Name: "echo", Arguments: `{}`}
			prior := []Message{{Role: "user", Content: "continue", ConnectorProvenance: value}, {Role: "assistant", ToolCalls: []ToolCall{call}, ConnectorProvenance: value}, {Role: "tool", ToolCallID: call.ID, BudgetPending: true, ConnectorProvenance: value}}
			ctx := context.WithValue(t.Context(), approvedTaskBudgetKey{}, true)
			response, err := env.agent.ResumeFromConfirmation(ctx, ProcessMessageRequest{ConnectorProvenance: value, Claims: &types.Claims{UserID: "alice"}, Budget: mkBudget(t, BudgetCaps{})}, prior)
			if err != nil {
				t.Fatal(err)
			}
			if len(response.ToolCalls) != 1 || response.Messages[2].BudgetPending || response.ConnectorProvenance != value || turn.MessagesProvenance(response.Messages) != value {
				t.Fatal("replaced pending result lost provenance")
			}
		})
	}
}
