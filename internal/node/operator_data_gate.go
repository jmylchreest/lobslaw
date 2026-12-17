package node

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jmylchreest/lobslaw/internal/grpcinterceptors"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/pkg/mtls"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

const (
	operatorDataAuditTimeout = 5 * time.Second
	forgetAllAction          = "memory:forget:all"
)

type operatorDataGate struct {
	action   string
	resource string
}

// operatorDataGates lists every cluster RPC that changes person data or policy.
var operatorDataGates = map[string]operatorDataGate{
	"/lobslaw.v1.MemoryService/Store":               {"memory:store", "memory:*"},
	"/lobslaw.v1.MemoryService/EpisodicAdd":         {"memory:episodic_add", "memory:*"},
	"/lobslaw.v1.MemoryService/Forget":              {"memory:forget", "memory:*"},
	"/lobslaw.v1.MemoryService/Dream":               {"memory:dream", "memory:*"},
	"/lobslaw.v1.MemoryService/Reembed":             {"memory:reembed", "memory:*"},
	"/lobslaw.v1.MemoryService/SetRecordVisibility": {"memory:set_visibility", "memory:*"},
	"/lobslaw.v1.IdentityService/Rebind":            {"identity:rebind", "identity:*"},
	"/lobslaw.v1.PolicyService/AddRule":             {"policy:add_rule", "policy:*"},
	"/lobslaw.v1.PolicyService/RevokeApprovalRules": {"policy:revoke_approvals", "policy:*"},
	"/lobslaw.v1.PolicyService/RevokeSessionGrants": {"policy:revoke_session_grants", "policy:*"},
}

// operatorDataGateInterceptor admits an operator certificate on a data write only with the operator role and a policy grant.
func operatorDataGateInterceptor(node func() *Node) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		// DECISION: one method-keyed interceptor, not per-handler checks; it sees the Forget requester and keeps services free of node wiring.
		gate, ok := operatorDataGates[info.FullMethod]
		if !ok {
			return handler(ctx, req)
		}
		cert := grpcinterceptors.VerifiedPeerCert(ctx)
		if cert == nil {
			return nil, status.Error(codes.PermissionDenied, "data writes require a verified certificate")
		}
		if !mtls.IsOperatorCert(cert) {
			return handler(ctx, req)
		}
		n := node()
		if n == nil {
			return nil, status.Error(codes.Unavailable, "node is starting")
		}
		argv := gateArgv(req)
		decision, err := n.authorizeOperatorData(ctx, cert.Subject.CommonName, gate, req)
		if err != nil {
			return nil, err
		}
		actor := "operator:" + cert.Subject.CommonName
		if err := n.auditOperatorData(ctx, actor, gate, decision, append(argv, "phase=admitted"), nil); err != nil {
			return nil, status.Error(codes.Unavailable, "cannot audit data write")
		}
		resp, herr := handler(ctx, req)
		if aerr := n.auditOperatorData(ctx, actor, gate, decision, append(argv, "phase=completed"), herr); aerr != nil && n.log != nil {
			n.log.Warn("operator data audit append failed", "action", gate.action, "err", aerr)
		}
		return resp, herr
	}
}

func (n *Node) authorizeOperatorData(ctx context.Context, subject string, gate operatorDataGate, req any) (policy.Decision, error) {
	if n.policyEngine == nil {
		return policy.Decision{}, status.Error(codes.PermissionDenied, "data writes require an operator certificate and a data policy grant")
	}
	roles := n.resolveUserRoles(subject)
	if !slices.Contains(roles, "operator") {
		return policy.Decision{}, status.Error(codes.PermissionDenied, "certificate identity must hold the configured operator data role")
	}
	claims := &types.Claims{UserID: subject, Roles: roles}
	decision, err := n.policyEngine.Evaluate(ctx, claims, gate.action, gate.resource)
	if err != nil || decision.Effect != types.EffectAllow {
		return policy.Decision{}, status.Errorf(codes.PermissionDenied, "%s requires an explicit data policy grant", gate.action)
	}
	if f, ok := req.(*pb.ForgetRequest); ok && strings.TrimSpace(f.GetRequester()) == "" {
		if all, aerr := n.policyEngine.Evaluate(ctx, claims, forgetAllAction, gate.resource); aerr != nil || all.Effect != types.EffectAllow {
			return policy.Decision{}, status.Errorf(codes.PermissionDenied, "forget without a requester needs the separate %s grant", forgetAllAction)
		}
	}
	return decision, nil
}

func gateArgv(req any) []string {
	switch r := req.(type) {
	case *pb.ForgetRequest:
		return []string{"requester=" + r.GetRequester(), "dry_run=" + strconv.FormatBool(r.GetDryRun())}
	case *pb.AddRuleRequest:
		return []string{"rule=" + r.GetRule().GetId()}
	case *pb.RebindRequest:
		return []string{"from=" + r.GetFrom(), "to=" + r.GetTo()}
	default:
		return nil
	}
}

func (n *Node) auditOperatorData(ctx context.Context, actor string, gate operatorDataGate, decision policy.Decision, argv []string, result error) error {
	if n.auditLog == nil {
		return errors.New("audit unavailable")
	}
	outcome := "success"
	if result != nil {
		outcome = result.Error()
	}
	digest := sha256.Sum256([]byte(outcome))
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), operatorDataAuditTimeout)
	defer cancel()
	return n.auditLog.Append(auditCtx, types.AuditEntry{
		ActorScope: actor, Action: gate.action, Target: gate.resource, PolicyRule: decision.RuleID, Effect: decision.Effect,
		Argv: argv, ResultHash: fmt.Sprintf("%x", digest),
	})
}
