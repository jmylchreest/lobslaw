package compute

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// isLocalOnly reports whether ctx carries a per-turn local-only restriction.
func isLocalOnly(ctx context.Context) bool {
	return turn.RestrictionsFrom(ctx).GetLocalOnly()
}

// The trust floor is enforced at EVERY candidate in the backup walk,
// not just the first.
//
// A floor checked at the first candidate and nowhere after is not a
// floor: the whole point of a backup is that it is used when something
// has gone wrong, so a failover is exactly when the floor would
// otherwise be lowered — silently, and at the moment content leaves.

// TrustUnsetFloor is the zero value: no floor configured. Named
// rather than written as a bare zero at each check, because "floor ==
// 0" reads as a comparison against the weakest tier when it actually
// means nobody set one.
const TrustUnsetFloor = types.TrustUnset

// ErrBelowTrustFloor is returned when nothing available meets the
// configured floor.
//
// Its own error, not a generic "all providers failed": the two send an
// operator to completely different places. One is an outage; this is a
// configuration that cannot serve a turn, and no amount of waiting
// fixes it.
type ErrBelowTrustFloor struct {
	Floor      types.TrustTier
	Considered []TrustCandidate
	// LocalOnly records a floor raised by the turn restriction; lowering the soul's min_trust_tier does not lift it.
	LocalOnly bool
	// PausedFloor keeps guidance from suggesting a policy change that cannot lower saved state.
	PausedFloor bool
}

func (e *ErrBelowTrustFloor) Error() string {
	if e.PausedFloor {
		return "no provider meets the routing floor saved by the paused turn; configure an eligible provider or restore its chain"
	}
	if len(e.Considered) == 0 {
		if e.LocalOnly {
			return "no local provider is configured for a local-only turn; add a provider that runs locally with trust_tier: local"
		}
		return fmt.Sprintf("no provider is configured at or above the trust floor %q", e.Floor)
	}
	parts := make([]string, 0, len(e.Considered))
	for _, c := range e.Considered {
		parts = append(parts, fmt.Sprintf("%s(%s)", c.Label, c.Tier))
	}
	sort.Strings(parts)
	// Every candidate is named with its tier, because "nothing meets
	// the floor" without the list leaves an operator diffing their own
	// config against a number they cannot see.
	if e.LocalOnly {
		return fmt.Sprintf(
			"work restricted to local providers; considered %s — configure a provider that actually runs locally, "+
				"set trust_tier: local on it, and include it in the chain",
			strings.Join(parts, ", "))
	}
	return fmt.Sprintf(
		"no provider meets the trust floor %q; considered %s — raise a provider's trust_tier "+
			"or lower min_trust_tier in SOUL.md",
		e.Floor, strings.Join(parts, ", "))
}

// TrustCandidate is a provider considered for a turn.
type TrustCandidate struct {
	Label string
	Tier  types.TrustTier
}

// MeetsFloor reports whether a candidate may carry content under this
// floor.
//
// An unset floor permits everything: an operator who has not opted in
// has not asked for a restriction, and inventing one would break every
// existing deployment on upgrade.
//
// An INVALID floor permits nothing. A typo is not an opt-out — the
// operator asked for a restriction and got a string the code does not
// recognise, and treating that as "no floor" would silently grant the
// opposite of what they wrote. Config validation catches this at boot;
// this is the second line.
//
// A candidate with an invalid or empty tier fails any set floor, for
// the same reason: an undeclared tier is not evidence of a high one.
func MeetsFloor(floor types.TrustTier, tier types.TrustTier) bool {
	if floor == TrustUnsetFloor {
		return true
	}
	if !floor.IsValid() {
		return false
	}
	if !tier.IsValid() {
		return false
	}
	return tier.AtLeast(floor)
}

// FloorOf reads the floor from a soul accessor, tolerating nil at
// every level.
//
// A function rather than a value because the soul is tunable at
// runtime: reading it once at construction would pin the floor to
// whatever it was at boot, and an operator raising it would find the
// change took effect in the prompt and not in the routing.
func FloorOf(soul func() *types.SoulConfig) types.TrustTier {
	if soul == nil {
		return TrustUnsetFloor
	}
	s := soul()
	if s == nil {
		return TrustUnsetFloor
	}
	return s.MinTrustTier
}

// roleMaySend reports whether tier may receive the turn; a local-only one never leaves the host.
func roleMaySend(ctx context.Context, tier types.TrustTier) bool {
	return MeetsFloor(effectiveFloor(ctx, types.TrustUnset, nil), tier)
}
