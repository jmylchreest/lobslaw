package turn

import (
	"context"
	"errors"
	"fmt"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

// ErrInvalidFloor marks an unparseable saved floor so a corrupt checkpoint fails closed.
var ErrInvalidFloor = errors.New("invalid routing floor")

type routingFloorKey struct{}

// WithRoutingFloor keeps the stronger floor on ctx: a resume may raise, never lower, a floor.
func WithRoutingFloor(ctx context.Context, floor types.TrustTier) context.Context {
	if StrongerFloor(RoutingFloorFrom(ctx), floor) == floor {
		return context.WithValue(ctx, routingFloorKey{}, floor)
	}
	return ctx
}

// RoutingFloorFrom returns the strongest floor on ctx, or unset when none was ever saved.
func RoutingFloorFrom(ctx context.Context) types.TrustTier {
	floor, _ := ctx.Value(routingFloorKey{}).(types.TrustTier)
	return floor
}

// StrongerFloor picks the stricter of two floors; unset never weakens a tier.
func StrongerFloor(a, b types.TrustTier) types.TrustTier {
	if b.IsValid() && (!a.IsValid() || b > a) {
		return b
	}
	return a
}

// RoutingFloorWire reads a saved floor; unparseable saved text fails closed, not unset.
func RoutingFloorWire(wire string) (types.TrustTier, error) {
	floor, err := types.ParseTrustTier(wire)
	if err != nil {
		return types.TrustUnset, fmt.Errorf("%w: %q", ErrInvalidFloor, wire)
	}
	return floor, nil
}
