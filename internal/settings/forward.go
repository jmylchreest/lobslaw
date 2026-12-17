package settings

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jmylchreest/lobslaw/internal/grpcinterceptors"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/mtls"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// LeaderConn yields the connection to the current Raft leader.
type LeaderConn func(ctx context.Context) (*grpc.ClientConn, error)

// NewForwarder sends a write to the leader, which runs policy, audit and the save.
func NewForwarder(leader LeaderConn) Forwarder {
	return func(ctx context.Context, claims *types.Claims, key string, value *int64, revision uint64) (Change, error) {
		conn, err := leader(ctx)
		if err != nil {
			return Change{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		req := &pb.ChangeSettingRequest{
			Identity: &pb.ConsoleIdentity{Claims: turn.ClaimsToProto(claims), Principal: principalOf(claims.UserID)},
			Key:      key, Revision: revision, Clear: value == nil,
		}
		if value != nil {
			req.Value = *value
		}
		out, err := pb.NewSettingsServiceClient(conn).ChangeSetting(ctx, req)
		if err != nil {
			return Change{}, fromStatus(err)
		}
		return Change{Key: out.GetKey(), Revision: out.GetRevision(), Before: out.GetBefore(), After: out.GetAfter(), Source: out.GetSource()}, nil
	}
}

func fromStatus(err error) error {
	msg := status.Convert(err).Message()
	switch status.Code(err) {
	case codes.PermissionDenied:
		return ErrForbidden
	case codes.Unauthenticated:
		return ErrUnauthenticated
	case codes.Aborted:
		return fmt.Errorf("%w: %s", memory.ErrClaimConflict, msg)
	case codes.NotFound:
		return ErrNoOverride
	case codes.InvalidArgument:
		return fmt.Errorf("%w: %s", ErrOutOfBounds, msg)
	case codes.FailedPrecondition:
		return fmt.Errorf("%w: %s", ErrNotConfigured, msg)
	case codes.Internal:
		return fmt.Errorf("settings: the leader failed the change: %s", msg)
	}
	return fmt.Errorf("%w: leader: %w", ErrUnavailable, err)
}

func toStatus(err error) error {
	switch {
	case errors.Is(err, ErrUnauthenticated):
		return status.Error(codes.Unauthenticated, err.Error())
	case errors.Is(err, ErrForbidden):
		return status.Error(codes.PermissionDenied, err.Error())
	case errors.Is(err, memory.ErrClaimConflict):
		return status.Error(codes.Aborted, err.Error())
	case errors.Is(err, ErrNoOverride):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, ErrNotTier1), errors.Is(err, ErrOutOfBounds):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, ErrNotConfigured):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, ErrUnavailable):
		return status.Error(codes.Unavailable, err.Error())
	}
	return status.Error(codes.Internal, "settings write failed")
}

func principalOf(userID string) string {
	userID = strings.TrimSpace(userID)
	if userID == "" || strings.HasPrefix(userID, identity.KindUser+":") {
		return userID
	}
	return identity.User(userID).String()
}

// Server is the leader's side of SettingsService.
type Server struct {
	pb.UnimplementedSettingsServiceServer
	Admin *Admin
}

// ChangeSetting runs a write forwarded by a node peer, trusting its claims only because the peer's certificate is a node certificate.
func (s *Server) ChangeSetting(ctx context.Context, in *pb.ChangeSettingRequest) (*pb.ChangeSettingResponse, error) {
	cert := grpcinterceptors.VerifiedPeerCert(ctx)
	if cert == nil || mtls.IsOperatorCert(cert) {
		return nil, status.Error(codes.PermissionDenied, "settings writes are forwarded by node peers only")
	}
	claims := turn.ClaimsFromProto(in.GetIdentity().GetClaims())
	if claims == nil || claims.UserID == "" || in.GetIdentity().GetPrincipal() != principalOf(claims.UserID) {
		return nil, status.Error(codes.InvalidArgument, "verified claims and matching canonical principal are required")
	}
	var value *int64
	if !in.GetClear() {
		v := in.GetValue()
		value = &v
	}
	change, err := s.Admin.WriteOnLeader(ctx, claims, in.GetKey(), value, in.GetRevision())
	if err != nil {
		return nil, toStatus(err)
	}
	return &pb.ChangeSettingResponse{Key: change.Key, Revision: change.Revision, Before: change.Before, After: change.After, Source: change.Source}, nil
}
