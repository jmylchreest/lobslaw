package turn

import (
	"testing"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestStrongerFloor(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		a, b, want types.TrustTier
	}{
		{"unset never weakens unset", types.TrustUnset, types.TrustUnset, types.TrustUnset},
		{"unset never weakens public", types.TrustUnset, types.TrustPublic, types.TrustPublic},
		{"unset never weakens local", types.TrustUnset, types.TrustLocal, types.TrustLocal},
		{"public yields to local", types.TrustPublic, types.TrustLocal, types.TrustLocal},
		{"local never weakens public", types.TrustLocal, types.TrustPublic, types.TrustLocal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := StrongerFloor(tc.a, tc.b); got != tc.want {
				t.Fatalf("StrongerFloor(%v, %v) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}
