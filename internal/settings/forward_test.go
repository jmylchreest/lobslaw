package settings

import (
	"errors"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jmylchreest/lobslaw/internal/memory"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestErrorsSurviveTheTripToTheLeaderAndBack(t *testing.T) {
	t.Parallel()
	for _, want := range []error{ErrUnauthenticated, ErrForbidden, memory.ErrClaimConflict, ErrNoOverride, ErrNotTier1, ErrNotConfigured, ErrUnavailable} {
		got := fromStatus(toStatus(want))
		match := errors.Is(got, want)
		if want == ErrNotTier1 {
			match = errors.Is(got, ErrOutOfBounds)
		}
		if !match {
			t.Errorf("%v came back as %v", want, got)
		}
	}
	if errors.Is(fromStatus(toStatus(errors.New("boom"))), ErrUnavailable) {
		t.Error("an unclassified leader failure was reported as retryable")
	}
	if !errors.Is(fromStatus(status.Error(codes.Unimplemented, "old leader")), ErrUnavailable) {
		t.Error("a leader without the service must read as retryable")
	}
}

func TestTheLeaderServiceTakesNoClaimsFromACallerWithoutANodeCertificate(t *testing.T) {
	t.Parallel()
	rig := newAdminRig(t)
	srv := &Server{Admin: rig.admin}
	_, err := srv.ChangeSetting(t.Context(), &pb.ChangeSettingRequest{Key: KeyMaxToolCalls, Value: 7})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("err = %v, want PermissionDenied", err)
	}
	if rig.store.saves != 0 || len(rig.audit.entries) != 0 {
		t.Fatal("an unauthenticated peer reached the store or the audit log")
	}
}
