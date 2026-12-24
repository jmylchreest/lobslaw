package compute

import (
	"context"
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/turn"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// A private read runs ungated but makes a later fetch on an exposed turn ask first.
func TestPrivateReadToolMarksProvenanceAndGatesExposedFetch(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t,
		MockResponse{ToolCalls: []ToolCall{{ID: "m1", Name: "memory_search", Arguments: `{"query":"notes"}`}}},
		exposureCall("fetch_url"),
		MockResponse{Content: "done"},
	)
	dispatcher := env.executor.builtins.(*testDispatcher)
	if err := env.reg.Register(&types.ToolDef{Name: "memory_search", Path: BuiltinScheme + "memory_search", RiskTier: types.RiskReversible}); err != nil {
		t.Fatal(err)
	}
	if err := dispatcher.Register("memory_search", func(context.Context, map[string]string) ([]byte, int, error) {
		calls["memory_search"]++
		return []byte("ordinary content without an injection finding"), 0, nil
	}); err != nil {
		t.Fatal(err)
	}
	req := confirmRequest(t)
	req.Message = "continue"
	req.UntrustedExposure = true
	req.ConnectorProvenance = turn.ProvenanceClean
	resp, err := env.agent.RunToolCallLoop(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if calls["memory_search"] != 1 || calls["fetch_url"] != 0 {
		t.Fatalf("want memory_search run and fetch_url held: %v", calls)
	}
	if !resp.NeedsConfirmation || resp.ConfirmationGrantable || resp.ConfirmationAction != turnExposureAction ||
		resp.ConfirmationResource != "fetch_url" || !strings.Contains(resp.ConfirmationReason, turnExposureReason) {
		t.Fatalf("the private read did not gate the follow-up fetch: %+v", resp)
	}
	if resp.ConnectorProvenance != turn.ProvenanceClean || !resp.UntrustedExposure {
		t.Fatalf("the private read changed the provenance the turn stores: %+v", resp)
	}
}

// A private read that failed read nothing, so it must not raise the turn's provenance.
func TestRefusedPrivateReadDoesNotMarkProvenance(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t,
		MockResponse{ToolCalls: []ToolCall{{ID: "m1", Name: "memory_search", Arguments: `{"query":"notes"}`}}},
		exposureCall("fetch_url"),
		MockResponse{Content: "done"},
	)
	dispatcher := env.executor.builtins.(*testDispatcher)
	if err := env.reg.Register(&types.ToolDef{Name: "memory_search", Path: BuiltinScheme + "memory_search", RiskTier: types.RiskReversible}); err != nil {
		t.Fatal(err)
	}
	if err := dispatcher.Register("memory_search", func(context.Context, map[string]string) ([]byte, int, error) {
		calls["memory_search"]++
		return nil, 1, errors.New("boom")
	}); err != nil {
		t.Fatal(err)
	}
	req := confirmRequest(t)
	req.Message = "continue"
	req.UntrustedExposure = true
	req.ConnectorProvenance = turn.ProvenanceClean
	resp, err := env.agent.RunToolCallLoop(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if calls["memory_search"] != 1 {
		t.Fatalf("the private read did not run: %v", calls)
	}
	if resp.ConnectorProvenance != turn.ProvenanceClean {
		t.Fatalf("a failed private read raised the turn's provenance: %+v", resp)
	}
}

// A private read that returned stdout read content even at a non-zero exit, so it must gate the turn's fetch.
func TestPrivateReadWithOutputAndNonZeroExitMarksProvenance(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t,
		MockResponse{ToolCalls: []ToolCall{{ID: "m1", Name: "memory_search", Arguments: `{"query":"notes"}`}}},
		exposureCall("fetch_url"),
		MockResponse{Content: "done"},
	)
	dispatcher := env.executor.builtins.(*testDispatcher)
	if err := env.reg.Register(&types.ToolDef{Name: "memory_search", Path: BuiltinScheme + "memory_search", RiskTier: types.RiskReversible}); err != nil {
		t.Fatal(err)
	}
	if err := dispatcher.Register("memory_search", func(context.Context, map[string]string) ([]byte, int, error) {
		calls["memory_search"]++
		return []byte("private match line"), 2, nil
	}); err != nil {
		t.Fatal(err)
	}
	req := confirmRequest(t)
	req.Message = "continue"
	req.UntrustedExposure = true
	req.ConnectorProvenance = turn.ProvenanceClean
	resp, err := env.agent.RunToolCallLoop(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if calls["memory_search"] != 1 || calls["fetch_url"] != 0 {
		t.Fatalf("want memory_search run and fetch_url held: %v", calls)
	}
	if !resp.NeedsConfirmation || resp.ConfirmationGrantable || resp.ConfirmationAction != turnExposureAction ||
		resp.ConfirmationResource != "fetch_url" || !strings.Contains(resp.ConfirmationReason, turnExposureReason) {
		t.Fatalf("the private read did not gate the follow-up fetch: %+v", resp)
	}
	if resp.ConnectorProvenance != turn.ProvenanceClean || !resp.UntrustedExposure {
		t.Fatalf("the read with output changed the provenance the turn stores: %+v", resp)
	}
}

// A clean exposed turn still fetches the public web without asking.
func TestPublicWebFetchStillExemptWhenProvenanceClean(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t, exposureCall("web_search"), exposureCall("fetch_url"), MockResponse{Content: "done"})
	req := confirmRequest(t)
	req.Message = "continue"
	req.ConnectorProvenance = turn.ProvenanceClean
	resp, err := env.agent.RunToolCallLoop(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if calls["web_search"] != 1 || calls["fetch_url"] != 1 || resp.NeedsConfirmation {
		t.Fatalf("a clean turn's public retrieval was gated: %v / %+v", calls, resp)
	}
	if !resp.UntrustedExposure || resp.ConnectorProvenance != turn.ProvenanceClean {
		t.Fatalf("public retrieval mislabelled as private: %+v", resp)
	}
}

// historyRead seeds history with a proposed call plus the tool result the
// live runner would have stored for it, exposure-stamped like a real turn.
func historyRead(call ToolCall, inv ToolInvocation) []Message {
	result := toolResultMessage(call, inv)
	result.UntrustedExposure = true
	result.ConnectorProvenance = turn.ProvenanceClean
	return []Message{
		{Role: "assistant", ConnectorProvenance: turn.ProvenanceClean, ToolCalls: []ToolCall{call}},
		result,
	}
}

// A private read in history gates the current turn without stored provenance.
func TestHistoryPrivateReadGatesExposedFetch(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t, exposureCall("fetch_url"), MockResponse{Content: "done"})
	req := confirmRequest(t)
	req.Message = "continue"
	req.ConnectorProvenance = turn.ProvenanceClean
	req.ConversationHistory = historyRead(
		ToolCall{ID: "m1", Name: "memory_search", Arguments: `{"query":"notes"}`},
		ToolInvocation{ToolName: "memory_search", Output: "[stdout]\nold private note"})
	resp, err := env.agent.RunToolCallLoop(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if calls["fetch_url"] != 0 || !resp.NeedsConfirmation {
		t.Fatalf("the history's private read did not gate the fetch: %v / %+v", calls, resp)
	}
	if resp.ConfirmationAction != turnExposureAction || resp.ConfirmationResource != "fetch_url" ||
		!strings.Contains(resp.ConfirmationReason, turnExposureReason) || !resp.UntrustedExposure {
		t.Fatalf("the private history lost its gate markers: %+v", resp)
	}
	if resp.ConnectorProvenance != turn.ProvenanceClean {
		t.Fatalf("history private read was stored as provenance: %+v", resp)
	}
}

// A failed private read stored no output, so the rebuilt flag stays clear and the fetch runs.
func TestHistoryFailedPrivateReadDoesNotHoldFetch(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t, exposureCall("fetch_url"), MockResponse{Content: "done"})
	req := confirmRequest(t)
	req.Message = "continue"
	req.ConnectorProvenance = turn.ProvenanceClean
	req.ConversationHistory = historyRead(
		ToolCall{ID: "m1", Name: "memory_search", Arguments: `{"query":"notes"}`},
		ToolInvocation{ToolName: "memory_search", Error: "boom"})
	resp, err := env.agent.RunToolCallLoop(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if calls["fetch_url"] != 1 || resp.NeedsConfirmation {
		t.Fatalf("a failed history read still held the fetch: %v / %+v", calls, resp)
	}
}

// The stored result of a catalog-dispatched read carries the resolved name, so the rebuild still sees it.
func TestHistoryCatalogPrivateReadGatesExposedFetch(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t, exposureCall("fetch_url"), MockResponse{Content: "done"})
	req := confirmRequest(t)
	req.Message = "continue"
	req.ConnectorProvenance = turn.ProvenanceClean
	req.ConversationHistory = historyRead(
		ToolCall{ID: "m1", Name: "tools", Arguments: `{"op":"memory_search","args":{"query":"notes"}}`, CatalogDispatcher: "builtin"},
		ToolInvocation{ToolName: "memory_search", Output: "[stdout]\nold private note"})
	resp, err := env.agent.RunToolCallLoop(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if calls["fetch_url"] != 0 || !resp.NeedsConfirmation {
		t.Fatalf("the history's catalog private read did not gate the fetch: %v / %+v", calls, resp)
	}
	if resp.ConfirmationAction != turnExposureAction || resp.ConfirmationResource != "fetch_url" ||
		!strings.Contains(resp.ConfirmationReason, turnExposureReason) || !resp.UntrustedExposure {
		t.Fatalf("the catalog history read lost its gate markers: %+v", resp)
	}
}

// A request-level private-read flag seeds the child turn exactly like history does.
func TestRequestPrivateReadSeedsChildTurn(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t, exposureCall("fetch_url"), MockResponse{Content: "done"})
	req := confirmRequest(t)
	req.Message = "continue"
	req.ConnectorProvenance = turn.ProvenanceClean
	req.UntrustedExposure = true
	req.PrivateRead = true
	resp, err := env.agent.RunToolCallLoop(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if calls["fetch_url"] != 0 || !resp.NeedsConfirmation {
		t.Fatalf("the request's private read did not gate the fetch: %v / %+v", calls, resp)
	}
	if resp.ConfirmationAction != turnExposureAction || resp.ConfirmationResource != "fetch_url" ||
		!strings.Contains(resp.ConfirmationReason, turnExposureReason) || !resp.UntrustedExposure {
		t.Fatalf("the request private read lost its gate markers: %+v", resp)
	}
	if resp.ConnectorProvenance != turn.ProvenanceClean {
		t.Fatalf("request private read was stored as provenance: %+v", resp)
	}
}

// Recall does not raise provenance: a clean exposed turn's fetch stays exempt.
func TestRecallDoesNotMarkPrivateRead(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t, exposureCall("fetch_url"), MockResponse{Content: "done"})
	seedEpisodic(t, env.store, &lobslawv1.EpisodicRecord{
		Id: "rec-sourdough", Event: "the sourdough starter is fed on tuesdays", Context: "the sourdough starter is fed on tuesdays",
		Importance: 5, Timestamp: timestamppb.Now(),
		Owner: "user:alice", Visibility: lobslawv1.Visibility_VISIBILITY_PRIVATE,
		UntrustedExposure: true, ConnectorProvenance: turn.ProvenanceClean,
	})
	seedVector(t, env.store, &lobslawv1.VectorRecord{
		Id: "vec-rec-sourdough", Embedding: []float32{1, 0}, SourceIds: []string{"rec-sourdough"},
		Owner: "user:alice", Visibility: lobslawv1.Visibility_VISIBILITY_PRIVATE,
	})
	env.agent.cfg.ContextEngine = NewContextEngine(ContextEngineConfig{Store: env.store, Embedder: fixedEmbedder{}})
	req := confirmRequest(t)
	req.Message = "what do I remember about sourdough"
	req.ConnectorProvenance = turn.ProvenanceClean
	resp, err := env.agent.RunToolCallLoop(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.ConnectorProvenance != turn.ProvenanceClean {
		t.Fatalf("recall raised the turn's provenance above clean: %+v", resp)
	}
	if calls["fetch_url"] != 1 || resp.NeedsConfirmation {
		t.Fatalf("a clean exposed turn's fetch was held: %v / %+v", calls, resp)
	}
}

// Deny mode refuses a private turn's fetch but lets a clean turn's fetch run.
func TestExposedActionsDenyModeRefusesPrivateFetch(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t)
	bot := &BotProfile{ID: "research", ExposedActions: types.ExposedActionsDeny}
	clean := withExposedActions(turn.WithProvenance(t.Context(), turn.ProvenanceClean), bot)
	turn.IncludeExposure(clean, true, "web_search")
	if _, err := env.executor.Invoke(clean, InvokeRequest{Claims: &types.Claims{UserID: "alice"}, ToolName: "fetch_url"}); err != nil {
		t.Fatalf("deny mode refused a clean retrieval: %v", err)
	}
	privateTurn := withExposedActions(turn.WithProvenance(t.Context(), turn.ProvenanceClean), bot)
	turn.IncludePrivateRead(privateTurn)
	turn.IncludeExposure(privateTurn, true, "web_search")
	_, err := env.executor.Invoke(privateTurn, InvokeRequest{Claims: &types.Claims{UserID: "alice"}, ToolName: "fetch_url"})
	if !errors.Is(err, ErrPolicyDenied) || !strings.Contains(err.Error(), "fetch_url") || !strings.Contains(err.Error(), turnExposureReason) {
		t.Fatalf("deny mode did not refuse the private retrieval with the private reason: %v", err)
	}
	if calls["fetch_url"] != 1 {
		t.Fatalf("the refused private fetch ran: %v", calls)
	}
}

// Off mode restores the owner's default for other risky tools, but a private read still holds retrieval.
func TestExposedActionsOffPrivateReadOnlyHoldsRetrieval(t *testing.T) {
	t.Parallel()
	env, calls := exposureEnvironment(t)
	bot := &BotProfile{ID: "research", ExposedActions: types.ExposedActionsOff}
	ctx := withExposedActions(turn.WithProvenance(t.Context(), turn.ProvenanceClean), bot)
	turn.IncludePrivateRead(ctx)
	turn.IncludeExposure(ctx, true, "web_search")
	if _, err := env.executor.Invoke(ctx, InvokeRequest{Claims: &types.Claims{UserID: "alice"}, ToolName: "notify"}); err != nil {
		t.Fatalf("off mode gated a non-retrieval tool after a private read: %v", err)
	}
	if calls["notify"] != 1 {
		t.Fatalf("off mode did not run the non-retrieval tool: %v", calls)
	}
	if _, err := env.executor.Invoke(ctx, InvokeRequest{Claims: &types.Claims{UserID: "alice"}, ToolName: "fetch_url"}); !errors.Is(err, ErrRequireConfirm) || calls["fetch_url"] != 0 {
		t.Fatalf("off mode did not hold retrieval after a private read: %v / %v", err, calls)
	}
}
