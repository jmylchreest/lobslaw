package node

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/profilememory"
	"github.com/jmylchreest/lobslaw/internal/singleton"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

const (
	profileReadTimeout   = time.Second
	profileReviewPoll    = 2 * time.Second
	profileModelTimeout  = 45 * time.Second
	profileWriteResource = "pinned:profile"

	profileRead    = pb.ProfileMemoryAction_PROFILE_MEMORY_ACTION_READ
	profileEnable  = pb.ProfileMemoryAction_PROFILE_MEMORY_ACTION_ENABLE
	profileDisable = pb.ProfileMemoryAction_PROFILE_MEMORY_ACTION_DISABLE
	profileForget  = pb.ProfileMemoryAction_PROFILE_MEMORY_ACTION_FORGET
)

type profileMemoryServer struct {
	pb.UnimplementedProfileMemoryServiceServer
	n *Node
}

func (s *profileMemoryServer) ProfileMemory(ctx context.Context, req *pb.ProfileMemoryRequest) (*pb.ProfileMemoryResponse, error) {
	n := s.n
	if n.cfg.RestoreMode || !n.cfg.MemoryProfileReview || n.pinnedStore == nil || !n.store.ProfileMemoryActive() {
		return nil, status.Error(codes.FailedPrecondition, "profile review requires an enabled memory node and active data contract 11")
	}
	if !n.raft.IsLeader() {
		return nil, status.Error(codes.FailedPrecondition, "profile memory requires the Raft leader")
	}
	if n.raft.Raft.VerifyLeader().Error() != nil {
		return nil, status.Error(codes.Unavailable, "profile memory leader unavailable")
	}
	if strings.TrimSpace(req.GetUserId()) == "" || req.GetUserId() == types.AnonymousUserID {
		return nil, status.Error(codes.InvalidArgument, "profile owner required")
	}
	if err := n.raft.Barrier(profileReadTimeout); err != nil {
		return nil, status.Error(codes.Unavailable, "profile memory could not read committed state")
	}
	var err error
	switch req.Action {
	case profileRead:
	case profileEnable, profileDisable:
		err = n.pinnedStore.SetProfileMemory(ctx, req.UserId, req.Action == profileEnable)
	case profileForget:
		err = n.pinnedStore.ForgetLearned(ctx, req.UserId, req.Field)
	default:
		return nil, status.Error(codes.InvalidArgument, "unknown profile memory action")
	}
	if err != nil {
		switch {
		case errors.Is(err, memory.ErrEntryNotFound):
			return nil, status.Error(codes.NotFound, "learned preference not found")
		case errors.Is(err, memory.ErrClaimConflict):
			return nil, status.Error(codes.Aborted, "profile changed concurrently; inspect it and try again")
		default:
			return nil, status.Error(codes.Unavailable, "profile change could not be committed")
		}
	}
	profile, err := n.pinnedStore.Get(memory.PinnedProfile, req.UserId)
	if err != nil {
		return nil, err
	}
	return &pb.ProfileMemoryResponse{Profile: profile}, nil
}

type profileMemoryAdapter struct{ n *Node }

func (n *Node) gatewayProfileMemory() gateway.ProfileMemory {
	if !n.cfg.MemoryProfileReview || n.raft == nil || n.pinnedStore == nil {
		return nil
	}
	return profileMemoryAdapter{n}
}

func (a profileMemoryAdapter) Generation(ctx context.Context, ref gateway.SessionRef) string {
	if !a.n.verifiedProfileOwner(ctx, ref.Channel, ref.ChannelID, ref.UserID) {
		return ""
	}
	record, err := a.n.requestProfileMemory(ctx, ref.UserID, profileRead, "")
	if err != nil || !record.GetProfileMemory().GetEnabled() {
		return ""
	}
	return record.GetProfileMemory().GetGeneration()
}

func (a profileMemoryAdapter) Command(ctx context.Context, ref gateway.SessionRef, action, field string) (string, error) {
	if !a.n.verifiedProfileOwner(ctx, ref.Channel, ref.ChannelID, ref.UserID) {
		return "", errors.New("profile memory requires a verified user; bind the numeric Telegram ID if you use a username")
	}
	userID := ref.UserID
	switch action {
	case "on", "off":
		op := profileEnable
		if action == "off" {
			op = profileDisable
		}
		if _, err := a.n.requestProfileMemory(ctx, userID, op, ""); err != nil {
			return "", err
		}
		return "Automatic profile memory is " + action + ". Use /profile_memory show to inspect saved entries.", nil
	case "forget":
		if len(profilememory.Values(field)) == 0 {
			return "", fmt.Errorf("choose a learned field from /profile_memory show")
		}
		if _, err := a.n.requestProfileMemory(ctx, userID, profileForget, field); err != nil {
			return "", err
		}
		return "Removed learned preference: " + field + ".", nil
	case "", "show":
		record, err := a.n.requestProfileMemory(ctx, userID, profileRead, "")
		if err != nil {
			return "", err
		}
		var out strings.Builder
		state := record.GetProfileMemory()
		if state.GetEnabled() {
			out.WriteString("Automatic profile memory is on.\n")
		} else {
			out.WriteString("Automatic profile memory is off.\n")
		}
		for _, entry := range record.Entries {
			fmt.Fprintf(&out, "- Manual: %s\n", entry)
		}
		for _, field := range profilememory.Fields() {
			if entry := profilememory.Entry(field, state.GetLearned()[field]); entry != "" {
				fmt.Fprintf(&out, "- Learned (%s): %s\n", field, entry)
			}
		}
		out.WriteString("Remove a learned preference with /profile_memory forget <field>. To change a manual pin, ask the assistant in a private chat.")
		return out.String(), nil
	default:
		return "", errors.New("use /profile_memory on, off, show, or forget <field>")
	}
}

func (n *Node) requestProfileMemory(ctx context.Context, userID string, action pb.ProfileMemoryAction, field string) (*pb.PinnedMemory, error) {
	owner := n.identityResolver().Resolve(userID)
	if owner.IsZero() || owner.IsBot() || owner.ID() == types.AnonymousUserID || !n.cfg.MemoryProfileReview {
		return nil, errors.New("profile memory unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, profileReadTimeout)
	defer cancel()
	req := &pb.ProfileMemoryRequest{UserId: owner.ID(), Action: action, Field: field}
	if n.raft != nil && n.raft.IsLeader() {
		response, err := (&profileMemoryServer{n: n}).ProfileMemory(ctx, req)
		return response.GetProfile(), err
	}
	var last error
	for _, address := range n.profileMemoryPeers() {
		var response *pb.ProfileMemoryResponse
		response, last = n.readPeerProfileMemory(ctx, address, req)
		if last == nil {
			return response.GetProfile(), nil
		}
		// A peer that rejected the request before doing any work is safe
		// to skip. A timed-out mutation may already have committed.
		code := status.Code(last)
		if ctx.Err() != nil || (action != profileRead && code != codes.FailedPrecondition && code != codes.Unimplemented) {
			break
		}
	}
	if last != nil {
		return nil, fmt.Errorf("profile memory: %w", last)
	}
	return nil, errors.New("profile memory leader unavailable")
}

func (n *Node) profileMemoryPeers() []string {
	if n.raft != nil {
		if address := string(n.raft.LeaderAddress()); address != "" {
			return []string{address}
		}
		return nil
	}
	var addresses []string
	if n.registry != nil {
		for _, peer := range n.registry.List() {
			if peer.Address != "" && (slices.Contains(peer.Functions, types.FunctionMemory) || slices.Contains(peer.Functions, types.FunctionPolicy)) {
				addresses = append(addresses, peer.Address)
			}
		}
	}
	for _, address := range n.cfg.SeedNodes {
		if !slices.Contains(addresses, address) {
			addresses = append(addresses, address)
		}
	}
	return addresses
}

func (n *Node) readPeerProfileMemory(ctx context.Context, address string, req *pb.ProfileMemoryRequest) (*pb.ProfileMemoryResponse, error) {
	conn, err := n.dialer()(ctx, address)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	return pb.NewProfileMemoryServiceClient(conn).ProfileMemory(ctx, req)
}

func (n *Node) verifiedProfileOwner(ctx context.Context, channel, address, userID string) bool {
	if !n.cfg.MemoryProfileReview || userID == "" || userID == types.AnonymousUserID {
		return false
	}
	if channel != "telegram" {
		return true
	}
	// A Telegram username can change hands. Only a numeric private
	// address or an operator binding for it can own learned preferences.
	id, err := strconv.ParseUint(address, 10, 64)
	if err != nil || id == 0 {
		return false
	}
	resolver := n.identityResolver()
	verified, err := resolver.ResolveChannel(ctx, channel, address, "tg-"+address)
	return err == nil && verified == resolver.Resolve(userID)
}

func (n *Node) learnedProfile(ctx context.Context, channel, address, userID string) []string {
	if !n.verifiedProfileOwner(ctx, channel, address, userID) {
		return nil
	}
	profile, err := n.requestProfileMemory(ctx, userID, profileRead, "")
	if err != nil || !profile.GetProfileMemory().GetEnabled() {
		return nil
	}
	return profilememory.VisibleEntries(profile.GetProfileMemory().GetLearned(), profile.Entries)
}

func (n *Node) profileReviewProvider() compute.LLMProvider {
	if n.providerRegistry == nil {
		return nil
	}
	entry, ok := n.providerRegistry.Get(n.cfg.Compute.Roles.Review.Provider)
	if !ok || !entry.TrustTier.AtLeast(types.TrustPrivate) {
		return nil
	}
	if s := n.Soul(); s != nil && !entry.TrustTier.AtLeast(s.Config.MinTrustTier) {
		return nil
	}
	return entry.Client
}

func (n *Node) startProfileReview(ctx context.Context) {
	if n.cfg.RestoreMode || !n.cfg.MemoryProfileReview || n.pinnedStore == nil || n.leaderGate == nil || n.policyEngine == nil {
		return
	}
	n.background.Go(ctx, func(ctx context.Context) {
		err := singleton.Run(ctx, n.leaderGate, "profile-memory", n.log, func(ctx context.Context) error {
			if n.profileReviewProvider() == nil {
				n.log.Warn("profile review requires an explicit private or local review provider on the Raft leader")
			}
			store := memory.NewProfileReviewStore(n.raft, n.pinnedStore)
			ticker := time.NewTicker(profileReviewPoll)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-ticker.C:
					err := n.reviewProfileOnce(ctx, store)
					if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, types.ErrNotFound) && !errors.Is(err, memory.ErrClaimConflict) {
						n.log.Warn("profile review could not complete", "error_type", fmt.Sprintf("%T", err))
					}
				}
			}
		})
		if err != nil && ctx.Err() == nil {
			n.log.Warn("profile review stopped", "error_type", fmt.Sprintf("%T", err))
		}
	})
}

func (n *Node) reviewProfileOnce(ctx context.Context, store *memory.ProfileReviewStore) error {
	provider := n.profileReviewProvider()
	if provider == nil {
		return nil
	}
	window, err := store.Next(ctx)
	if err != nil {
		return err
	}
	claim, err := store.Claim(ctx, window)
	if err != nil {
		return err
	}
	pinned, evidence, err := store.Read(window, claim)
	if err != nil {
		return err
	}
	var sources []compute.ProfileEvidence
	for _, seq := range slices.Sorted(maps.Keys(evidence)) {
		if n.allowProfileWrite(ctx, window, seq) {
			sources = append(sources, compute.ProfileEvidence{Sequence: seq, Text: evidence[seq]})
		}
	}
	var facts []*pb.ProfileReviewFact
	if len(sources) != 0 && window.Attempts < memory.ProfileReviewAttempts {
		existing := profilememory.Entries(pinned.GetProfileMemory().GetLearned())
		callCtx, cancel := context.WithTimeout(ctx, profileModelTimeout)
		candidates, err := compute.ReviewProfile(callCtx, provider, sources, existing)
		cancel()
		if err != nil {
			return err
		}
		facts = n.profileFacts(ctx, window, candidates)
	}
	return store.Finish(ctx, window, claim, pinned.Revision, facts)
}

func (n *Node) allowProfileWrite(ctx context.Context, window *pb.ProfileReviewWindow, seq uint64) bool {
	for _, source := range window.Ready[:memory.ProfileReviewInterval] {
		if source.Seq != seq || source.Scope == "" {
			continue
		}
		claims := &types.Claims{UserID: window.UserId, Scope: source.Scope, Roles: n.resolveUserRoles(window.UserId)}
		decision, err := n.policyEngine.Evaluate(ctx, claims, compute.MemoryWriteAction, profileWriteResource)
		return err == nil && decision.Effect == types.EffectAllow
	}
	return false
}

func (n *Node) profileFacts(ctx context.Context, window *pb.ProfileReviewWindow, candidates []compute.ProfileCandidate) []*pb.ProfileReviewFact {
	byField := make(map[string]*pb.ProfileReviewFact)
	for _, candidate := range candidates {
		if !n.allowProfileWrite(ctx, window, candidate.Sequence) {
			continue
		}
		old, exists := byField[candidate.Field]
		switch {
		case !exists:
			byField[candidate.Field] = &pb.ProfileReviewFact{Field: candidate.Field, Value: candidate.Value, SourceSeq: candidate.Sequence}
		case old != nil && old.Value != candidate.Value:
			byField[candidate.Field] = nil
		}
	}
	var facts []*pb.ProfileReviewFact
	for _, field := range profilememory.Fields() {
		if fact := byField[field]; fact != nil {
			facts = append(facts, fact)
		}
	}
	return facts
}
