package memory

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/dataformat"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

const upgradeTimeout = 10 * time.Second

type UpgradePeer struct {
	ID               string
	Supported        []uint32
	State            dataformat.ContractState
	AutomaticTargets []uint32
	AutomaticReady   bool
	AppliedIndex     uint64
}

func (p *UpgradePeer) supports(target uint32) error {
	if p == nil || !slices.Contains(p.Supported, target) {
		return fmt.Errorf("member does not support contract %d", target)
	}
	return nil
}

// SetUpgradeProbe is installed before the gRPC server starts accepting calls.
func (n *RaftNode) SetUpgradeProbe(probe func(context.Context, raft.Server) (*UpgradePeer, error)) {
	n.upgradeProbe = probe
}

func (n *RaftNode) UpgradeStatus() (*pb.UpgradeStatusResponse, error) {
	state, err := n.fsm.store.ContractState()
	if err != nil {
		return nil, err
	}
	out := &pb.UpgradeStatusResponse{NodeId: string(n.nodeID), SupportedContracts: dataformat.SupportedContracts(), ActiveContract: state.Active, Epoch: state.Epoch, AppliedIndex: n.fsm.lastApplied(), LeaderAddress: string(n.LeaderAddress())}
	out.AutomaticTargets = dataformat.AutomaticTargets()
	out.AutomaticReady = n.automaticReady != nil && n.automaticReady()
	_, out.AutomaticBlocker = state.AutomaticStep()
	if !out.AutomaticReady {
		out.AutomaticBlocker = "local node is not ready for automatic activation"
	}
	if t := state.Prepared; t != nil {
		out.Prepared = transitionCommand("prepare", *t)
		out.PreparedIndex = t.Index
	}
	return out, nil
}

func transitionCommand(action string, t dataformat.Transition) *pb.UpgradeCommand {
	return &pb.UpgradeCommand{Action: action, TransitionId: t.ID, ExpectedEpoch: t.Epoch, Target: t.Target, MembershipIndex: t.MembershipIndex, MembershipFingerprint: t.MembershipFingerprint, MemberIds: slices.Clone(t.Members)}
}

// ErrProposalRefused marks a proposal the leader refuses on its content, so retrying the same write cannot succeed.
var ErrProposalRefused = errors.New("raft: proposal refused")

// proposalRefusedError keeps the refusal's own text and reports it to a forwarding follower as a definite error, not an outage.
type proposalRefusedError struct{ error }

func (e proposalRefusedError) Unwrap() error { return e.error }

func (proposalRefusedError) Is(target error) bool { return target == ErrProposalRefused }

func (e proposalRefusedError) GRPCStatus() *status.Status {
	return status.New(codes.InvalidArgument, e.Error())
}

func (n *RaftNode) validateProposal(raw []byte) error {
	var entry pb.LogEntry
	if err := proto.Unmarshal(raw, &entry); err != nil {
		return proposalRefusedError{err}
	}
	if entry.GetUpgrade() != nil {
		return proposalRefusedError{errors.New("upgrade control requires the operator upgrade service")}
	}
	state, err := n.fsm.store.ContractState()
	if err != nil {
		return err
	}
	if sessionAppendNeedsExpectation(&entry, state) {
		return proposalRefusedError{errors.New("session append requires an expected session at data contract 16")}
	}
	if err = validateContractEntry(&entry, state); err != nil {
		return proposalRefusedError{err}
	}
	return nil
}

func (n *RaftNode) ChangeUpgrade(ctx context.Context, req *pb.ChangeUpgradeRequest) (*pb.UpgradeStatusResponse, error) {
	if req != nil && req.Action == "prepare" && dataformat.IsAutomaticID(req.TransitionId) {
		return nil, errors.New("automatic transition IDs are reserved for cluster control")
	}
	return n.changeUpgrade(ctx, req, "", 0)
}

// HandOffLeadership transfers leadership to a caught-up voter using the upgrade safety checks.
func (n *RaftNode) HandOffLeadership(ctx context.Context) (raft.ServerID, error) {
	if n.Raft.State() != raft.Leader {
		return "", nil
	}
	cfg := n.Raft.GetConfiguration()
	if err := cfg.Error(); err != nil {
		return "", err
	}
	if !slices.ContainsFunc(cfg.Configuration().Servers, func(s raft.Server) bool { return s.ID != n.nodeID && s.Suffrage == raft.Voter }) {
		return "", nil
	}
	ctx, cancel := controlContext(ctx, upgradeTimeout)
	defer cancel()
	lease, before, err := n.readControl(ctx)
	if err != nil {
		return "", err
	}
	lease.release()
	candidates := slices.DeleteFunc(slices.Clone(before.servers), func(s raft.Server) bool { return s.ID == n.nodeID || s.Suffrage != raft.Voter })
	slices.SortFunc(candidates, func(a, b raft.Server) int { return cmp.Compare(a.ID, b.ID) })
	var failures []error
	deadline, _ := ctx.Deadline()
	for i, member := range candidates {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if n.upgradeProbe == nil {
			return "", errors.New("leadership hand-off: member verification unavailable")
		}
		attemptCtx, cancelAttempt := context.WithTimeout(ctx, time.Until(deadline)/time.Duration(len(candidates)-i))
		peer, err := n.upgradeProbe(attemptCtx, member)
		if err == nil {
			switch {
			case peer == nil || peer.ID != string(member.ID):
				err = errors.New("member identity mismatch")
			case peer.State.Active != before.state.Active || peer.State.Epoch != before.state.Epoch || peer.AppliedIndex < before.applied:
				err = errors.New("member has not caught up")
			default:
				err = peer.supports(before.state.Required())
			}
		}
		if err == nil {
			_, err = n.ChangeUpgrade(attemptCtx, &pb.ChangeUpgradeRequest{Action: "transfer", TargetNodeId: string(member.ID)})
		}
		cancelAttempt()
		if err == nil {
			return member.ID, nil
		}
		failures = append(failures, fmt.Errorf("member %s: %w", member.ID, err))
	}
	if len(failures) == 0 {
		return "", nil
	}
	return "", fmt.Errorf("leadership hand-off: no qualifying voter: %w", errors.Join(failures...))
}

func (n *RaftNode) changeUpgrade(ctx context.Context, req *pb.ChangeUpgradeRequest, automaticFence string, automaticIndex uint64) (*pb.UpgradeStatusResponse, error) {
	if req == nil {
		return nil, errors.New("upgrade request required")
	}
	ctx, cancel := controlContext(ctx, upgradeTimeout)
	defer cancel()
	lease, before, err := n.readControl(ctx)
	if err != nil {
		return nil, err
	}
	lease.release()
	if req.Action == "transfer" {
		return n.transferUpgradeLeader(ctx, before, req.TargetNodeId)
	}
	if req.Action == "remove" {
		return n.removeUpgradeMember(ctx, before, req.TargetNodeId)
	}
	if automaticFence != "" {
		if before.automaticFence() != automaticFence {
			return nil, errControlChanged
		}
		step, reason := before.state.AutomaticStep()
		if reason != "" || req.Action != step.Action || req.TransitionId != step.ID || req.Target != step.Target || req.ExpectedEpoch != step.Epoch {
			return nil, errors.New("automatic request does not match durable transition")
		}
	}
	state := before.state
	ids := make([]string, 0, len(before.servers))
	for _, server := range before.servers {
		ids = append(ids, string(server.ID))
	}
	slices.Sort(ids)
	t := dataformat.Transition{ID: req.TransitionId, Target: req.Target, Epoch: req.ExpectedEpoch, MembershipIndex: before.index, MembershipFingerprint: configurationFingerprint(before.servers), Members: ids, Index: 1}
	if state.Prepared != nil {
		t.MembershipIndex = state.Prepared.MembershipIndex
	} else if state.CompletedID == req.TransitionId && state.Completed != nil {
		t.MembershipIndex = state.Completed.MembershipIndex
	}
	if _, err := state.Advance(req.Action, t, dataformat.SupportedContracts()); err != nil {
		return nil, err
	}
	if state.CompletedID == req.TransitionId {
		return n.UpgradeStatus()
	}
	// Abort needs quorum and the prepared membership, but not unavailable peers.
	if req.Action != "abort" {
		if err := n.checkUpgradeMembers(ctx, before.servers, state, t, req.Action == "finalize"); err != nil {
			return nil, err
		}
	}
	if automaticFence != "" {
		// Audit admission and ordinary writes may advance the log after planning.
		// Require the observed plan watermark, not a moving post-audit target.
		readiness := before
		if automaticIndex > before.applied {
			return nil, errControlChanged
		}
		readiness.applied = automaticIndex
		if err := n.checkAutomaticMembers(ctx, readiness); err != nil {
			return nil, err
		}
	}
	lease, after, err := n.readControl(ctx)
	if err != nil {
		return nil, err
	}
	defer lease.release()
	if !before.matches(after) {
		return nil, errControlChanged
	}
	raw, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_Upgrade{Upgrade: transitionCommand(req.Action, t)}})
	if err != nil {
		return nil, err
	}
	result, err := n.applyControl(ctx, lease, before.generation, raw)
	if err != nil {
		return nil, err
	}
	if applyErr, ok := result.(error); ok {
		return nil, applyErr
	}
	return n.UpgradeStatus()
}

func (n *RaftNode) checkUpgradeMembers(ctx context.Context, servers []raft.Server, state dataformat.ContractState, t dataformat.Transition, finalize bool) error {
	for _, server := range servers {
		var peer *UpgradePeer
		if server.ID == n.nodeID {
			peer = &UpgradePeer{ID: string(n.nodeID), Supported: dataformat.SupportedContracts(), State: state}
		} else {
			if n.upgradeProbe == nil {
				return errors.New("upgrade member probe unavailable")
			}
			var err error
			probeCtx, cancel := context.WithTimeout(ctx, upgradeTimeout)
			peer, err = n.upgradeProbe(probeCtx, server)
			cancel()
			if err != nil {
				return fmt.Errorf("member %s is not ready: %w", server.ID, err)
			}
		}
		if peer == nil || peer.ID != string(server.ID) {
			return fmt.Errorf("member %s identity mismatch", server.ID)
		}
		if err := peer.supports(t.Target); err != nil {
			return fmt.Errorf("member %s: %w", server.ID, err)
		}
		if peer.State.Active != state.Active || peer.State.Epoch != state.Epoch {
			return fmt.Errorf("member %s has not caught up to the active contract", server.ID)
		}
		if finalize {
			p := peer.State.Prepared
			if p == nil || p.ID != t.ID || p.Target != t.Target || p.MembershipIndex != t.MembershipIndex || p.MembershipFingerprint != t.MembershipFingerprint || !slices.Equal(p.Members, t.Members) || p.Index != state.Prepared.Index {
				return fmt.Errorf("member %s has not durably prepared this transition", server.ID)
			}
		}
	}
	return nil
}

// The pinned Raft GetConfiguration API returns index zero. Fence preparation
// with the applied barrier index and compare the complete configuration,
// including addresses and suffrage, on every continuation.
func configurationFingerprint(servers []raft.Server) string {
	servers = slices.Clone(servers)
	slices.SortFunc(servers, func(a, b raft.Server) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	raw, _ := json.Marshal(servers)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (n *RaftNode) transferUpgradeLeader(ctx context.Context, before controlView, id string) (*pb.UpgradeStatusResponse, error) {
	if id == "" {
		return nil, errors.New("target node id required")
	}
	if id == string(n.nodeID) {
		return n.UpgradeStatus()
	}
	for _, member := range before.servers {
		if string(member.ID) != id || member.Suffrage != raft.Voter {
			continue
		}
		if n.upgradeProbe == nil {
			return nil, errors.New("member verification unavailable")
		}
		remote, err := n.upgradeProbe(ctx, member)
		if err != nil {
			return nil, err
		}
		if remote == nil || remote.ID != id {
			return nil, errors.New("member identity mismatch")
		}
		if err := remote.supports(before.state.Required()); err != nil {
			return nil, err
		}
		lease, after, err := n.readControl(ctx)
		if err != nil {
			return nil, err
		}
		defer lease.release()
		if !before.matches(after) {
			return nil, errControlChanged
		}
		future, err := n.enqueueControl(ctx, before.generation, func(time.Duration) raft.Future { return n.Raft.LeadershipTransferToServer(member.ID, member.Address) })
		if err != nil {
			return nil, err
		}
		if err := lease.wait(ctx, future); err != nil {
			return nil, err
		}
		return n.UpgradeStatus()
	}
	return nil, errors.New("target is not a configured voter")
}

func (n *RaftNode) removeUpgradeMember(ctx context.Context, before controlView, id string) (*pb.UpgradeStatusResponse, error) {
	if id == "" {
		return nil, errors.New("target node id required")
	}
	if id == string(n.nodeID) {
		return nil, errors.New("cannot remove the leader; transfer leadership first")
	}
	if before.state.Prepared != nil {
		return nil, fmt.Errorf("membership is frozen by upgrade %s", before.state.Prepared.ID)
	}
	index := slices.IndexFunc(before.servers, func(server raft.Server) bool { return string(server.ID) == id })
	if index < 0 {
		return nil, errors.New("target is not a configured member")
	}
	member := before.servers[index]
	remaining := slices.DeleteFunc(slices.Clone(before.servers), func(server raft.Server) bool {
		return server.ID == member.ID || server.Suffrage != raft.Voter
	})
	if len(remaining) == 0 {
		return nil, errors.New("cannot remove the last voter")
	}
	reachable := 0
	if slices.ContainsFunc(remaining, func(server raft.Server) bool { return server.ID == n.nodeID }) {
		reachable++
	}
	for _, server := range remaining {
		// Stop once a majority answers, so a dead voter cannot use up the deadline.
		if reachable > len(remaining)/2 {
			break
		}
		if server.ID == n.nodeID {
			continue
		}
		if n.upgradeProbe == nil {
			return nil, errors.New("member verification unavailable")
		}
		probeCtx, cancel := context.WithTimeout(ctx, upgradeTimeout)
		peer, err := n.upgradeProbe(probeCtx, server)
		cancel()
		if err == nil && peer != nil && peer.ID == string(server.ID) {
			reachable++
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if reachable <= len(remaining)/2 {
		return nil, errors.New("remaining voters cannot form a reachable majority")
	}
	lease, after, err := n.readControl(ctx)
	if err != nil {
		return nil, err
	}
	defer lease.release()
	if !before.matches(after) {
		return nil, errControlChanged
	}
	future, err := n.enqueueControl(ctx, before.generation, func(time.Duration) raft.Future { return n.Raft.RemoveServer(member.ID, 0, 0) })
	if err != nil {
		return nil, err
	}
	if err := lease.wait(ctx, future); err != nil {
		return nil, err
	}
	return n.UpgradeStatus()
}
