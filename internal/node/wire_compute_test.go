package node

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/compute/research"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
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
	n := scheduledContextNode(t, provider)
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
