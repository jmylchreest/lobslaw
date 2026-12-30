package compute

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// `min_trust_tier` was parsed, validated, logged at boot and rendered
// into the system prompt — and enforced nowhere. The only code that
// checked it was Resolver.buildDecision, and nothing calls
// Resolver.Resolve: the turn path is the provider backup chain, which
// walked label to label with no notion of a tier.
//
// So an operator could set a floor, watch it appear in the prompt, and
// have a turn silently complete on a public provider the moment the
// primary returned a 429.

func TestAnUnsetFloorPermitsEverything(t *testing.T) {
	t.Parallel()
	for _, tier := range []types.TrustTier{types.TrustLocal, types.TrustPrivate, types.TrustPublic, types.TrustUnset} {
		if !MeetsFloor(types.TrustUnset, tier) {
			t.Errorf("tier %q was refused with no floor set", tier)
		}
	}
}

func TestTheFloorIsHonouredInBothDirections(t *testing.T) {
	t.Parallel()
	cases := []struct {
		floor, tier types.TrustTier
		want        bool
	}{
		{types.TrustPrivate, types.TrustLocal, true},
		{types.TrustPrivate, types.TrustPrivate, true},
		{types.TrustPrivate, types.TrustPublic, false},
		{types.TrustLocal, types.TrustPrivate, false},
		{types.TrustPublic, types.TrustPublic, true},
	}
	for _, c := range cases {
		if got := MeetsFloor(c.floor, c.tier); got != c.want {
			t.Errorf("MeetsFloor(%q, %q) = %v, want %v", c.floor, c.tier, got, c.want)
		}
	}
}

// A typo is not an opt-out. The operator asked for a restriction and
// wrote a string nothing recognises; treating that as "no floor" would
// grant the exact opposite of what they intended.
func TestAnInvalidFloorPermitsNothing(t *testing.T) {
	t.Parallel()
	if MeetsFloor(types.TrustTier(-3), types.TrustLocal) {
		t.Error("a typo'd floor permitted the most-trusted tier")
	}
	if MeetsFloor(types.TrustTier(-3), types.TrustPublic) {
		t.Error("a typo'd floor permitted a public provider")
	}
}

// An undeclared tier is not evidence of a high one.
func TestAProviderWithNoTierFailsAnySetFloor(t *testing.T) {
	t.Parallel()
	if MeetsFloor(types.TrustPublic, types.TrustUnset) {
		t.Error("a provider with no declared tier passed a floor")
	}
	if MeetsFloor(types.TrustPublic, types.TrustTier(999)) {
		t.Error("a provider with an invalid tier passed a floor")
	}
}

// The soul is tunable at runtime. Reading the floor once at
// construction would pin it to boot, and an operator raising it would
// find the change took effect in the prompt and not in the routing.
func TestTheFloorIsReadPerCall(t *testing.T) {
	t.Parallel()
	floor := types.TrustPublic
	get := func() *types.SoulConfig { return &types.SoulConfig{MinTrustTier: floor} }

	if got := FloorOf(get); got != types.TrustPublic {
		t.Fatalf("got %q", got)
	}
	floor = types.TrustLocal
	if got := FloorOf(get); got != types.TrustLocal {
		t.Errorf("got %q; the floor was captured rather than read", got)
	}
}

func TestFloorOfToleratesNilAtEveryLevel(t *testing.T) {
	t.Parallel()
	if got := FloorOf(nil); got != types.TrustUnset {
		t.Errorf("nil accessor = %q", got)
	}
	if got := FloorOf(func() *types.SoulConfig { return nil }); got != types.TrustUnset {
		t.Errorf("nil soul = %q", got)
	}
}

// --- the error -----------------------------------------------------

// Its own error, not a generic "all providers failed": one is an
// outage, the other is a configuration that cannot serve a turn, and
// no amount of waiting fixes the second.
func TestTheFloorErrorNamesEveryCandidateAndItsTier(t *testing.T) {
	t.Parallel()
	err := &ErrBelowTrustFloor{
		Floor: types.TrustPrivate,
		Considered: []TrustCandidate{
			{Label: "openrouter", Tier: types.TrustPublic},
			{Label: "groq", Tier: types.TrustPublic},
		},
	}
	msg := err.Error()
	for _, want := range []string{"private", "openrouter(public)", "groq(public)", "min_trust_tier"} {
		if !strings.Contains(msg, want) {
			t.Errorf("err = %q; missing %q", msg, want)
		}
	}
}

// Distinguishable by type, so a caller can tell an operator to fix
// config rather than to wait.
func TestTheFloorErrorIsDistinguishable(t *testing.T) {
	t.Parallel()
	var target *ErrBelowTrustFloor
	wrapped := errors.Join(errors.New("context"), &ErrBelowTrustFloor{Floor: types.TrustLocal})
	if !errors.As(wrapped, &target) {
		t.Fatal("errors.As did not find it through a wrap")
	}
	if target.Floor != types.TrustLocal {
		t.Errorf("floor = %q", target.Floor)
	}
}

func TestTheFloorErrorReadsWithNoCandidates(t *testing.T) {
	t.Parallel()
	msg := (&ErrBelowTrustFloor{Floor: types.TrustLocal}).Error()
	if !strings.Contains(msg, "local") || strings.Contains(msg, "considered ") {
		t.Errorf("err = %q", msg)
	}
}

func TestBareDispatchEnforcesTrustFloor(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"no registry", "no primary", "empty chain"} {
		for _, source := range []string{"unset", "public", "private", "local", "invalid", "saved", "chain", "work"} {
			for _, tier := range []types.TrustTier{types.TrustUnset, types.TrustPublic, types.TrustPrivate, types.TrustTier(75), types.TrustLocal, types.TrustTier(-1), types.TrustTier(101)} {
				t.Run(fmt.Sprintf("%s/%s/%s", path, source, tier), func(t *testing.T) {
					t.Parallel()
					provider := NewMockProvider(MockResponse{Content: "served"})
					cfg := AgentConfig{Provider: provider, ProviderTrust: tier}
					ctx := t.Context()
					floor := types.TrustUnset
					switch source {
					case "public":
						floor = types.TrustPublic
					case "private":
						floor = types.TrustPrivate
					case "local", "saved", "chain", "work":
						floor = types.TrustLocal
					case "invalid":
						floor = types.TrustTier(-1)
					}
					switch source {
					case "saved":
						ctx = turn.WithRoutingFloor(ctx, floor)
					case "chain":
						ctx = WithRoute(ctx, &Route{MinTrustTier: floor})
					case "work":
						ctx = turn.WithRestrictions(ctx, &pb.WorkRestrictions{LocalOnly: true})
					default:
						cfg.Soul = func() *types.SoulConfig { return &types.SoulConfig{MinTrustTier: floor} }
					}
					if path != "no registry" {
						cfg.Providers = NewProviderRegistry()
						// A registry entry's tier must never be borrowed for an unrelated bare client.
						cfg.Providers.Register(ProviderEntry{Label: "unrelated", Client: NewMockProvider(), TrustTier: types.TrustLocal})
					}
					if path != "no primary" {
						cfg.PrimaryLabel = "missing"
					}
					a, err := NewAgent(cfg)
					if err != nil {
						t.Fatal(err)
					}
					result, err := a.dispatchWithBackup(ctx, ChatRequest{})
					allowed := source == "unset" || source != "invalid" && tier.IsValid() && tier.AtLeast(floor)
					if !allowed {
						below, ok := errors.AsType[*ErrBelowTrustFloor](err)
						if !ok || result != nil || provider.CallCount() != 0 {
							t.Fatalf("refusal dispatched: result=%+v calls=%d err=%v", result, provider.CallCount(), err)
						}
						if below.Floor != floor || below.LocalOnly != (source == "work") || len(below.Considered) != 1 || below.Considered[0].Tier != tier {
							t.Fatalf("wrong floor refusal: %+v", below)
						}
						return
					}
					if err != nil || result == nil || provider.CallCount() != 1 || result.entry.TrustTier != tier || result.entry.Client != provider {
						t.Fatalf("permitted dispatch lost client metadata: result=%+v calls=%d err=%v", result, provider.CallCount(), err)
					}
				})
			}
		}
	}
}

func TestBareDispatchAdmittedProviderFailure(t *testing.T) {
	t.Parallel()
	failure := errors.New("transport failed")
	provider := NewMockProvider(MockResponse{Err: failure})
	a, err := NewAgent(AgentConfig{Provider: provider, ProviderTrust: types.TrustLocal})
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.dispatchWithBackup(turn.WithRoutingFloor(t.Context(), types.TrustLocal), ChatRequest{})
	if !errors.Is(err, failure) || provider.CallCount() != 1 {
		t.Fatalf("admitted provider failure changed: calls=%d err=%v", provider.CallCount(), err)
	}
}
