package node

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/compute/research"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// A research finding from a local-only turn must never reach raft: the
// refusal lives in memory.Remember — the one door — and it fires before
// any raft apply. The raft stack here is nil on purpose: without that
// guard the write would fall over on "remember: no raft", so seeing a
// local-only refusal instead proves both the guard and its ordering.
func TestResearchWriteRefusedUnderLocalOnly(t *testing.T) {
	store := crossOwnerTestStore(t)
	svc := memory.NewService(nil, store, nil)
	adapter := &researchMemoryAdapter{svc: svc}

	ctx := turn.WithRestrictions(t.Context(), &pb.WorkRestrictions{LocalOnly: true})
	id, err := adapter.WriteEpisodic(ctx, "a finding that must not leave the host", []string{"research"})
	if err == nil {
		t.Fatalf("WriteEpisodic under LocalOnly returned id %q, want refusal", id)
	}
	if id != "" {
		t.Errorf("id = %q on refusal; want empty", id)
	}
	// EpisodicAdd wraps the sentinel through status.Error, so the
	// sentinel itself does not survive; the message must still say why.
	if !strings.Contains(err.Error(), "local-only") {
		t.Errorf("err = %q; want the local-only refusal, not a raft or store failure", err)
	}
}

// Counting forwards to the real service so the test catches even refused persistence attempts.
type researchCountingMemory struct {
	researchMemoryAdapter
	calls int
}

func (m *researchCountingMemory) WriteEpisodic(ctx context.Context, content string, tags []string) (string, error) {
	m.calls++
	return m.researchMemoryAdapter.WriteEpisodic(ctx, content, tags)
}

type researchNotification struct{ body string }

func (n *researchNotification) Notify(_ context.Context, _, _, body string) error {
	n.body = body
	return nil
}

func TestResearchLocalOnlySkipsPersistenceAndReportsUnsaved(t *testing.T) {
	report := strings.Repeat("Research findings. ", 300)
	provider := compute.NewMockProvider(compute.MockResponse{Content: `["one question"]`}, compute.MockResponse{Content: "worker finding"}, compute.MockResponse{Content: report})
	n := scheduledContextNodeWithTrust(t, provider, types.TrustLocal)
	writer := &researchCountingMemory{svc: memory.NewService(n.raft, n.store, nil)}
	notify := &researchNotification{}
	coord := research.NewCoordinator(research.Config{Agent: n.agent, LLMProvider: provider, Memory: writer, Notify: notify})
	ctx := turn.WithIdentity(t.Context(), turn.Identity{Principal: identity.User("alice")})
	ctx = turn.WithRestrictions(ctx, &pb.WorkRestrictions{LocalOnly: true})
	result, err := coord.Run(ctx, research.Request{TaskID: "local-research", Question: "one question", Depth: 1, OriginatorChannel: "test", Claims: &types.Claims{UserID: "alice"}})
	if err != nil {
		t.Fatal(err)
	}
	if writer.calls != 0 || result.MemoryID != "" || result.Report != report {
		t.Errorf("writes=%d memory=%q report preserved=%v", writer.calls, result.MemoryID, result.Report == report)
	}
	if strings.Contains(notify.body, "full report in memory") || !strings.Contains(notify.body, "not saved") {
		t.Errorf("unsaved report notification is misleading: %s", notify.body)
	}
}

func TestResearchCommitmentRefusesLocalOnly(t *testing.T) {
	provider := compute.NewMockProvider(compute.MockResponse{Content: `["one question"]`}, compute.MockResponse{Content: "worker finding"}, compute.MockResponse{Content: strings.Repeat("Research findings. ", 300)})
	n := scheduledContextNode(t, provider)
	n.llmProvider = provider
	n.memorySvc = memory.NewService(n.raft, n.store, nil)
	c := &pb.AgentCommitment{Id: "local-research", Params: map[string]string{"question": "private question", "depth": "1"}, WorkRestrictions: &pb.WorkRestrictions{LocalOnly: true}}
	if err := n.runResearchCommitment(t.Context(), c); !errors.Is(err, compute.ErrLocalOnly) {
		t.Errorf("research commitment: err=%v; want local-only refusal", err)
	}
	if calls := provider.CallCount(); calls != 0 {
		t.Errorf("refused research made %d provider calls", calls)
	}
	for _, bucket := range []string{memory.BucketEpisodicRecords, memory.BucketVectorRecords, memory.BucketEmbedOutbox} {
		if err := n.store.ForEach(bucket, func(id string, _ []byte) error {
			t.Errorf("refused research wrote %s/%s", bucket, id)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBareProviderTierMatchesActualClient(t *testing.T) {
	for _, tc := range []struct {
		name                              string
		injected                          bool
		injectedTier, firstTier, mainTier types.TrustTier
		override                          bool
		allowed                           bool
	}{
		{name: "injected local", injected: true, injectedTier: types.TrustLocal, allowed: true},
		{name: "injected public", injected: true, injectedTier: types.TrustPublic},
		{name: "injected unset cannot borrow local config", injected: true, firstTier: types.TrustLocal},
		{name: "injected invalid cannot borrow local config", injected: true, injectedTier: types.TrustLocal + 1, firstTier: types.TrustLocal},
		{name: "injected local ignores public config", injected: true, injectedTier: types.TrustLocal, firstTier: types.TrustPublic, allowed: true},
		{name: "injected local main override", injected: true, injectedTier: types.TrustLocal, firstTier: types.TrustPublic, override: true, allowed: true},
		{name: "injected public main cannot borrow local config", injected: true, injectedTier: types.TrustPublic, firstTier: types.TrustLocal, mainTier: types.TrustLocal, override: true},
		{name: "configured first local", firstTier: types.TrustLocal, allowed: true},
		{name: "configured first public", firstTier: types.TrustPublic},
		{name: "configured first undeclared", firstTier: types.TrustUnset},
		{name: "configured first invalid", firstTier: types.TrustLocal + 1},
		{name: "configured ignores injection tier", injectedTier: types.TrustLocal, firstTier: types.TrustPublic},
		{name: "configured public main overrides local", firstTier: types.TrustLocal, mainTier: types.TrustPublic, override: true},
		{name: "configured local main overrides public", firstTier: types.TrustPublic, mainTier: types.TrustLocal, override: true, allowed: true},
		{name: "configured undeclared main overrides local", firstTier: types.TrustLocal, override: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := &Node{store: crossOwnerTestStore(t), log: slog.New(slog.DiscardHandler), toolRegistry: tools.NewRegistry()}
			n.cfg.LLMProviderTrust = tc.injectedTier
			n.cfg.Compute.Providers = []config.ProviderConfig{
				{Label: "first", Driver: compute.DriverMock, Model: "first", TrustTier: tc.firstTier},
				{Label: "main", Driver: compute.DriverMock, Model: "main", TrustTier: tc.mainTier},
			}
			if tc.override {
				n.cfg.Compute.Roles.Main.Provider = "main"
			} else {
				n.cfg.Compute.Providers = n.cfg.Compute.Providers[:1]
			}
			if tc.injected {
				n.cfg.LLMProvider = compute.NewMockProviderFunc(func(compute.ChatRequest, int) (compute.MockResponse, error) {
					return compute.MockResponse{Content: "injected"}, nil
				})
			}
			clients, err := n.wireLLMProviders()
			if err != nil {
				t.Fatal(err)
			}
			if err := n.wireRoleMap(clients); err != nil {
				t.Fatal(err)
			}
			// Drop the registry to exercise the bare fallback using the actual wired client.
			n.providerRegistry = nil
			if err := n.wireAgent(nil); err != nil {
				t.Fatal(err)
			}
			for _, mode := range []string{"saved floor", "local-only work", "unrestricted"} {
				t.Run(mode, func(t *testing.T) {
					before := make(map[string]int, len(clients))
					for label, client := range clients {
						before[label] = client.(*compute.MockProvider).CallCount()
					}
					budget, err := compute.NewTurnBudget(compute.BudgetCaps{})
					if err != nil {
						t.Fatal(err)
					}
					req := compute.ProcessMessageRequest{Message: "private", SystemPrompt: "test", Budget: budget, Claims: &types.Claims{UserID: "alice"}}
					switch mode {
					case "saved floor":
						req.RoutingFloor = types.TrustLocal
					case "local-only work":
						req.WorkRestrictions = &pb.WorkRestrictions{LocalOnly: true}
					}
					resp, err := n.agent.RunToolCallLoop(t.Context(), req)
					allowed := tc.allowed || mode == "unrestricted"
					if !allowed {
						if _, ok := errors.AsType[*compute.ErrBelowTrustFloor](err); !ok {
							t.Fatalf("bare provider refusal = %v, want ErrBelowTrustFloor", err)
						}
					} else if err != nil || resp == nil {
						t.Fatalf("bare provider failed: response=%+v err=%v", resp, err)
					}
					selected := "first"
					if tc.injected || tc.override {
						selected = "main"
					}
					for label, client := range clients {
						want := before[label]
						if allowed && label == selected {
							want++
						}
						if calls := client.(*compute.MockProvider).CallCount(); calls != want {
							t.Errorf("provider %q calls = %d, want %d", label, calls, want)
						}
					}
				})
			}
		})
	}
}
