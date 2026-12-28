package node

import (
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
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
