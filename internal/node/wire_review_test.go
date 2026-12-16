package node

import (
	"errors"
	"fmt"
	"testing"

	"github.com/hashicorp/raft"

	"github.com/jmylchreest/lobslaw/internal/bots"
	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestReviewStoreErrorsBecomeDefiniteConsoleErrors(t *testing.T) {
	forwarded := fmt.Errorf("%w: %w: limit reached", memory.ErrReviewInvalid, memory.ErrForwardRejected)
	for name, tc := range map[string]struct {
		in   error
		want error
	}{
		"not found":                {memory.ErrReviewNotFound, bots.ErrNotFound},
		"invalid record":           {fmt.Errorf("%w: repositories", memory.ErrReviewInvalid), console.ErrInvalid},
		"leader rejected a write":  {forwarded, console.ErrInvalid},
		"claim conflict":           {fmt.Errorf("%w: stale", memory.ErrClaimConflict), types.ErrConflict},
		"no leader":                {memory.ErrNoLeader, console.ErrUnavailable},
		"leader unreachable":       {fmt.Errorf("%w: dial", memory.ErrForwardUnavailable), console.ErrUnavailable},
		"leadership lost mid-call": {fmt.Errorf("%w: %w", memory.ErrNotLeader, raft.ErrLeadershipLost), console.ErrUnavailable},
	} {
		if got := reviewStoreError(tc.in); !errors.Is(got, tc.want) {
			t.Errorf("%s: %v does not match %v", name, got, tc.want)
		}
	}
	if got := reviewStoreError(nil); got != nil {
		t.Fatalf("nil became %v", got)
	}
	if got := errors.New("disk fault"); reviewStoreError(got) != got {
		t.Fatal("an unclassified fault must pass through unchanged")
	}
	if errors.Is(reviewStoreError(forwarded), console.ErrUnavailable) {
		t.Fatal("a definite rejection must not look retryable")
	}
}
