package policy

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/memory"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// Service is the gRPC-facing PolicyService. AddRule writes through
// Raft; Evaluate + SyncRules read through the local engine which
// hits the FSM-backed bbolt store. RequestConfirmation stays
// Unimplemented until Phase 6 wires Channel.Prompt dispatch.
type Service struct {
	lobslawv1.UnimplementedPolicyServiceServer

	raft   *memory.RaftNode
	engine *Engine
	// grants is the conversation-grant store, wired after
	// construction — see SetSessionGrants.
	grants *memory.SessionGrantStore
}

// NewService returns a Service backed by raft — every AddRule goes
// through the Raft leader so the rule replicates to every voter. An Engine
// is constructed over the same store so Evaluate sees every Applied
// rule immediately.
//
// A node passes its own evaluating engine to NewServiceWithEngine
// instead: a private engine shares the stored rules but not the
// in-memory defaults or registered conditions, so SyncRules and
// Evaluate would answer for a different policy than the one enforced.
func NewService(raft *memory.RaftNode) *Service {
	return NewServiceWithEngine(raft, NewEngine(raft.FSM().Store(), nil))
}

// NewServiceWithEngine returns a Service that answers Evaluate and
// SyncRules from engine.
func NewServiceWithEngine(raft *memory.RaftNode, engine *Engine) *Service {
	return &Service{raft: raft, engine: engine}
}

// Engine exposes the policy engine so Phase 4.3 (tool executor) can
// call Evaluate directly without a gRPC round-trip for local checks.
func (s *Service) Engine() *Engine { return s.engine }

// Evaluate runs the rule set against the request and returns the
// effect. Reads hit the local store — no Raft round-trip needed for
// a read-only query.
func (s *Service) Evaluate(ctx context.Context, req *lobslawv1.EvaluateRequest) (*lobslawv1.EvaluateResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request required")
	}
	claims := claimsFromProto(req.Claims)
	dec, err := s.engine.Evaluate(ctx, claims, req.Action, req.Resource)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "evaluate: %v", err)
	}
	return &lobslawv1.EvaluateResponse{
		Effect: string(dec.Effect),
		RuleId: dec.RuleID,
		Reason: dec.Reason,
	}, nil
}

// SyncRules returns the complete set of rules this node evaluates, in
// evaluation order: stored rules by descending priority, id-tiebroken,
// then the engine's in-memory defaults, which apply only when no stored
// rule matched (see Engine.loadRules). Clients that want eventual
// consistency can call this periodically and reconcile against their
// local copy.
func (s *Service) SyncRules(_ context.Context, _ *lobslawv1.SyncRulesRequest) (*lobslawv1.SyncRulesResponse, error) {
	rules, err := s.engine.loadRules()
	if err != nil {
		return nil, status.Errorf(codes.Internal, "load rules: %v", err)
	}
	out := make([]*lobslawv1.PolicyRule, 0, len(rules))
	for _, r := range rules {
		out = append(out, ruleToProto(r))
	}
	return &lobslawv1.SyncRulesResponse{Rules: out}, nil
}

// AddRule replicates a PolicyRule via Raft. The returned Id matches
// what was written (caller may pre-set req.Rule.Id or leave empty for
// auto-generation).
func (s *Service) AddRule(ctx context.Context, req *lobslawv1.AddRuleRequest) (*lobslawv1.AddRuleResponse, error) {
	return s.addRule(ctx, req, s.raft.ApplyOrForward)
}

type SeedRuleResult struct {
	Written         bool
	ClusterRevision uint64
	Unstamped       bool
}

// AddRuleLeaderOnly applies a seed if the cluster revision and stored
// provenance permit it. Builtin seeds retain ownership of their legacy IDs.
func (s *Service) AddRuleLeaderOnly(ctx context.Context, rule *lobslawv1.PolicyRule, revision uint64, adoptUnstamped bool) (SeedRuleResult, error) {
	var result SeedRuleResult
	_, err := s.addRule(ctx, &lobslawv1.AddRuleRequest{Rule: rule}, func(ctx context.Context, data []byte, timeout time.Duration) (any, error) {
		return s.raft.ApplyContextIf(ctx, data, timeout, func() (bool, error) {
			write, err := s.checkSeed(rule, revision, adoptUnstamped, &result)
			result.Written = write
			return write, err
		})
	})
	if err != nil {
		result.Written = false
	}
	return result, err
}

func (s *Service) checkSeed(want *lobslawv1.PolicyRule, revision uint64, adoptUnstamped bool, result *SeedRuleResult) (bool, error) {
	cluster, err := s.ConfigRulesRevision()
	result.ClusterRevision = cluster
	if err != nil || revision < cluster {
		return false, err
	}
	cur, err := s.GetRule(want.Id)
	switch {
	case errors.Is(err, types.ErrNotFound):
		return true, nil
	case err != nil:
		return false, err
	case cur.CreatedBy == "":
		result.Unstamped = true
		return want.CreatedBy == RuleSourceSeed || adoptUnstamped, nil
	default:
		return cur.CreatedBy == want.CreatedBy && !proto.Equal(cur, want), nil
	}
}

// ConfigRulesRevision returns the highest revision stamped on a config rule.
// A caller using it to guard a write must hold the Raft proposal lease.
func (s *Service) ConfigRulesRevision() (uint64, error) {
	var revision uint64
	err := s.raft.FSM().Store().ForEach(memory.BucketPolicyRules, func(id string, raw []byte) error {
		var rule lobslawv1.PolicyRule
		if err := proto.Unmarshal(raw, &rule); err != nil {
			return fmt.Errorf("decode policy rule %q: %w", id, err)
		}
		if rule.CreatedBy == RuleSourceConfig {
			revision = max(revision, rule.ConfigRevision)
		}
		return nil
	})
	return revision, err
}

func (s *Service) addRule(ctx context.Context, req *lobslawv1.AddRuleRequest, apply func(context.Context, []byte, time.Duration) (any, error)) (*lobslawv1.AddRuleResponse, error) {
	if req == nil || req.Rule == nil {
		return nil, status.Error(codes.InvalidArgument, "rule is required")
	}
	if req.Rule.Id == "" {
		return nil, status.Error(codes.InvalidArgument, "rule.id is required (auto-generation lands with Phase 4)")
	}
	// Config seeding and approval minting both validate a subject
	// before they ever call this, but AddRule is the gRPC surface
	// underneath both of them, and any other authenticated caller can
	// reach it directly. Checked here too, so a rule the engine will
	// never match cannot be stored at all, over any path.
	if err := ValidateSubject(req.Rule.Subject); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}

	entry := &lobslawv1.LogEntry{
		Op: lobslawv1.LogOp_LOG_OP_PUT,
		Id: req.Rule.Id,
		Payload: &lobslawv1.LogEntry_PolicyRule{
			PolicyRule: req.Rule,
		},
	}
	data, err := proto.Marshal(entry)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "marshal log entry: %v", err)
	}

	res, err := apply(ctx, data, policyApplyTimeout)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "raft apply: %v", err)
	}
	if fsmErr, ok := res.(error); ok && fsmErr != nil {
		return nil, status.Errorf(codes.Internal, "fsm apply: %v", fsmErr)
	}
	return &lobslawv1.AddRuleResponse{Id: req.Rule.Id}, nil
}

// GetRule reads a rule by id from the memory store. Helper for
// tests and the Phase 2.6 integration flow.
func (s *Service) GetRule(id string) (*lobslawv1.PolicyRule, error) {
	raw, err := s.raft.FSM().Store().Get(memory.BucketPolicyRules, id)
	if err != nil {
		return nil, fmt.Errorf("get rule %q: %w", id, err)
	}
	var rule lobslawv1.PolicyRule
	if err := proto.Unmarshal(raw, &rule); err != nil {
		return nil, fmt.Errorf("unmarshal rule: %w", err)
	}
	return &rule, nil
}

// claimsFromProto converts the wire Claims into the typed internal
// form. Timestamps pass through via protobuf's AsTime().
func claimsFromProto(p *lobslawv1.Claims) *types.Claims {
	if p == nil {
		return nil
	}
	c := &types.Claims{
		UserID:   p.UserId,
		Issuer:   p.Issuer,
		Audience: p.Audience,
		Scope:    p.Scope,
	}
	if len(p.Roles) > 0 {
		c.Roles = append([]string(nil), p.Roles...)
	}
	if p.ExpiresAt != nil {
		c.ExpiresAt = p.ExpiresAt.AsTime()
	}
	if p.IssuedAt != nil {
		c.IssuedAt = p.IssuedAt.AsTime()
	}
	return c
}

// ruleToProto is the inverse of the engine's protoToRule. Needed for
// SyncRules to return the stored rule set over the wire.
func ruleToProto(r types.PolicyRule) *lobslawv1.PolicyRule {
	conds := make([]*lobslawv1.Condition, 0, len(r.Conditions))
	for _, c := range r.Conditions {
		conds = append(conds, &lobslawv1.Condition{Key: c.Key, Op: c.Op, Value: c.Value})
	}
	out := &lobslawv1.PolicyRule{
		Id:             r.ID,
		Subject:        r.Subject,
		Action:         r.Action,
		Resource:       r.Resource,
		Effect:         string(r.Effect),
		Conditions:     conds,
		Priority:       int32(r.Priority),
		Scope:          r.Scope,
		CreatedBy:      r.CreatedBy,
		ConfigRevision: r.ConfigRevision,
	}
	if !r.CreatedAt.IsZero() {
		out.CreatedAt = timestamppb.New(r.CreatedAt)
	}
	return out
}
