package compute

import (
	"errors"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// A local-only turn restriction raises the floor, but the error message
// must not advise lowering SOUL.md min_trust_tier — that advice is
// wrong when the floor came from the per-turn restriction, not from
// the soul config.
func TestLocalOnlyFloorAdviceMentionsLocalNotSoul(t *testing.T) {
	t.Parallel()
	candidates := []TrustCandidate{
		{Label: "cloud-a", Tier: types.TrustPublic},
		{Label: "cloud-b", Tier: types.TrustPrivate},
	}

	// LocalOnly case: floor raised by restriction.
	err := &ErrBelowTrustFloor{
		Floor:      types.TrustLocal,
		Considered: candidates,
		LocalOnly:  true,
	}
	msg := err.Error()
	// Must explain local-only and NOT mention SOUL.md.
	if !strings.Contains(msg, "restricted to local") {
		t.Errorf("local-only error missing 'restricted to local': %s", msg)
	}
	if strings.Contains(msg, "SOUL.md") {
		t.Errorf("local-only error mentions SOUL.md: %s", msg)
	}
	if strings.Contains(msg, "min_trust_tier") {
		t.Errorf("local-only error mentions min_trust_tier: %s", msg)
	}

	// Non-local-only case: floor from SOUL.md.
	err2 := &ErrBelowTrustFloor{
		Floor:      types.TrustLocal,
		Considered: candidates,
		LocalOnly:  false,
	}
	msg2 := err2.Error()
	// Must mention SOUL.md.
	if !strings.Contains(msg2, "SOUL.md") {
		t.Errorf("soul-floor error missing SOUL.md: %s", msg2)
	}
	if !strings.Contains(msg2, "min_trust_tier") {
		t.Errorf("soul-floor error missing min_trust_tier: %s", msg2)
	}

	// errors.As must still work.
	var target *ErrBelowTrustFloor
	wrapped := errors.Join(errors.New("context"), err)
	if !errors.As(wrapped, &target) {
		t.Fatal("errors.As did not find ErrBelowTrustFloor")
	}
	if !target.LocalOnly {
		t.Error("LocalOnly field not preserved after errors.Join")
	}
}

// A local-only dispatch with no local provider fails with the local-only
// advice, not the soul-floor advice.
func TestLocalOnlyDispatchFailureMentionsLocalAdvice(t *testing.T) {
	t.Parallel()
	// Wire an agent with only a public provider.
	a, _ := localOnlyAgent(t,
		localOnlyEntry{label: "public-api", tier: types.TrustPublic},
	)
	ctx := turn.WithRestrictions(t.Context(), &pb.WorkRestrictions{LocalOnly: true})
	_, err := a.dispatchWithBackup(ctx, ChatRequest{})
	if err == nil {
		t.Fatal("expected ErrBelowTrustFloor, got nil")
	}
	var below *ErrBelowTrustFloor
	if !errors.As(err, &below) {
		t.Fatalf("expected ErrBelowTrustFloor, got %T: %v", err, err)
	}
	if !below.LocalOnly {
		t.Errorf("LocalOnly field not set: %+v", below)
	}
	msg := below.Error()
	if !strings.Contains(msg, "restricted to local") {
		t.Errorf("error missing local-only advice: %s", msg)
	}
	if strings.Contains(msg, "SOUL.md") {
		t.Errorf("error mentions SOUL.md when floor is local-only: %s", msg)
	}
}
