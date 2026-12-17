package compute

import (
	"strings"
	"testing"
)

func TestContextEngineReadsRecallBoundsOncePerTurn(t *testing.T) {
	t.Parallel()
	maxRecall, maxTokens := 2, 300
	e := NewContextEngine(ContextEngineConfig{
		MaxRecall: 9, MaxRecallTokens: 9000,
		RecallLimits: func() (int, int) { return maxRecall, maxTokens },
	})

	first := e.forTurn()
	if first.maxRecall != 2 || first.maxRecallTokens != 300 {
		t.Fatalf("turn bounds = %d/%d, want 2/300 from the source, not the static 9/9000", first.maxRecall, first.maxRecallTokens)
	}
	maxRecall, maxTokens = 6, 600
	if first.maxRecall != 2 || first.maxRecallTokens != 300 {
		t.Fatal("a change after the turn started altered that turn's bounds")
	}
	if second := e.forTurn(); second.maxRecall != 6 || second.maxRecallTokens != 600 {
		t.Fatalf("next turn bounds = %d/%d, want 6/600", second.maxRecall, second.maxRecallTokens)
	}
	if e.maxRecall != 9 || e.maxRecallTokens != 9000 {
		t.Fatal("forTurn mutated the shared engine")
	}
}

func TestRecallBoundsFromTheSourceDriveRankAndAssemble(t *testing.T) {
	t.Parallel()
	maxRecall := 1
	e := NewContextEngine(ContextEngineConfig{RecallLimits: func() (int, int) { return maxRecall, 10000 }})
	run := func() int {
		turnEngine := e.forTurn()
		entries := []recallEntry{{rec: rec("1", "a"), score: 3}, {rec: rec("2", "b"), score: 2}, {rec: rec("3", "c"), score: 1}}
		return len(turnEngine.assemble(turnEngine.rank(entries), "test").Blocks)
	}
	if got := run(); got != 1 {
		t.Fatalf("blocks = %d, want 1", got)
	}
	maxRecall = 3
	if got := run(); got != 3 {
		t.Fatalf("blocks after the change = %d, want 3", got)
	}
}

func TestContextEngineWithoutASourceKeepsItsStaticBounds(t *testing.T) {
	t.Parallel()
	e := NewContextEngine(ContextEngineConfig{MaxRecall: 4, MaxRecallTokens: 400})
	if e.forTurn() != e {
		t.Fatal("an engine with no source should serve itself")
	}
}

func TestNonPositiveSourceBoundsFallBackToTheDefaults(t *testing.T) {
	t.Parallel()
	e := NewContextEngine(ContextEngineConfig{RecallLimits: func() (int, int) { return 0, -5 }})
	got := e.forTurn()
	if got.maxRecall != DefaultMaxRecall || got.maxRecallTokens != DefaultMaxRecallTokens {
		t.Fatalf("bounds = %d/%d, want the defaults", got.maxRecall, got.maxRecallTokens)
	}
}

func TestHistoryBudgetIsReadFromTheSourceAsEachTurnStarts(t *testing.T) {
	t.Parallel()
	env := newAgentEnv(t)
	history := make([]Message, 0, 40)
	for range 20 {
		history = append(history, Message{Role: "user", Content: strings.Repeat("word ", 40)}, Message{Role: "assistant", Content: strings.Repeat("reply ", 40)})
	}
	tail := 100
	env.agent.cfg.ContextBudget = ContextBudget{TailTokens: 1_000_000}
	env.agent.cfg.ContextBudgetSource = func() ContextBudget { return ContextBudget{TailTokens: tail} }

	small := env.agent.seedMessages(ProcessMessageRequest{Message: "hi", ConversationHistory: history})
	tail = 1_000_000
	large := env.agent.seedMessages(ProcessMessageRequest{Message: "hi", ConversationHistory: history})
	if len(small) >= len(history) || len(large) <= len(small) {
		t.Fatalf("seeded %d messages under a 100 token tail and %d under a huge one; the source was not read per turn", len(small), len(large))
	}
}
