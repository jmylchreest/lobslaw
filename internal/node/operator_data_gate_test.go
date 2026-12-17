package node

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"

	"github.com/jmylchreest/lobslaw/internal/audit"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/mtls"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type gateHarness struct {
	t     *testing.T
	n     *Node
	store *memory.Store
	sink  *audit.LocalSink
	calls int
	icept grpc.UnaryServerInterceptor
}

func newGateHarness(t *testing.T) *gateHarness {
	t.Helper()
	store := crossOwnerTestStore(t)
	sink, err := audit.NewLocalSink(audit.LocalConfig{Path: filepath.Join(t.TempDir(), "audit.jsonl")})
	if err != nil {
		t.Fatal(err)
	}
	log, err := audit.NewAuditLog(t.Context(), audit.Config{Sinks: []audit.AuditSink{sink}})
	if err != nil {
		t.Fatal(err)
	}
	n := &Node{policyEngine: policy.NewEngine(store, slog.Default()), auditLog: log}
	n.cfg.Users = []config.UserConfig{{ID: "alice", Roles: []string{"operator"}}}
	t.Cleanup(func() { _ = sink.Close() })
	h := &gateHarness{t: t, n: n, store: store, sink: sink}
	h.icept = operatorDataGateInterceptor(func() *Node { return n })
	return h
}

func (h *gateHarness) call(ctx context.Context, method string, req any) error {
	_, err := h.icept(ctx, req, &grpc.UnaryServerInfo{FullMethod: method}, func(context.Context, any) (any, error) {
		h.calls++
		return nil, nil
	})
	return err
}

func (h *gateHarness) allow(action string) {
	h.t.Helper()
	prefix, _, _ := strings.Cut(action, ":")
	resource := prefix + ":*"
	seedRule(h.t, h.store, &pb.PolicyRule{
		Id: "allow-" + action, Subject: "role:operator", Action: action,
		Resource: resource, Effect: "allow", Priority: 50,
	})
}

func (h *gateHarness) audited(action string) []types.AuditEntry {
	h.t.Helper()
	out, err := h.sink.Query(context.Background(), types.AuditFilter{Action: action})
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

func gateCtx(cn string, operator bool) context.Context {
	cert := &x509.Certificate{Subject: pkix.Name{CommonName: cn}}
	if operator {
		cert.Subject.OrganizationalUnit = []string{mtls.OperatorOU}
	}
	return peer.NewContext(context.Background(), &peer.Peer{
		AuthInfo: credentials.TLSInfo{State: tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{cert}}}},
	})
}

func TestOperatorDataGateRequiresRoleAndGrant(t *testing.T) {
	requests := map[string]any{
		"/lobslaw.v1.MemoryService/Store":               &pb.StoreRequest{},
		"/lobslaw.v1.MemoryService/EpisodicAdd":         &pb.EpisodicAddRequest{},
		"/lobslaw.v1.MemoryService/Forget":              &pb.ForgetRequest{Requester: "user:alice"},
		"/lobslaw.v1.MemoryService/Dream":               &pb.DreamRequest{},
		"/lobslaw.v1.MemoryService/Reembed":             &pb.ReembedRequest{},
		"/lobslaw.v1.MemoryService/SetRecordVisibility": &pb.SetRecordVisibilityRequest{},
		"/lobslaw.v1.IdentityService/Rebind":            &pb.RebindRequest{From: "a", To: "b"},
		"/lobslaw.v1.PolicyService/AddRule":             &pb.AddRuleRequest{Rule: &pb.PolicyRule{Id: "r"}},
		"/lobslaw.v1.PolicyService/RevokeApprovalRules": &pb.RevokeApprovalRulesRequest{},
		"/lobslaw.v1.PolicyService/RevokeSessionGrants": &pb.RevokeSessionGrantsRequest{},

		"/lobslaw.v1.EnrolmentService/DecideEnrolment":     &pb.DecideEnrolmentRequest{Id: "e"},
		"/lobslaw.v1.SkillService/ImportSkill":             &pb.ImportSkillRequest{Name: "s"},
		"/lobslaw.v1.SkillService/RemoveSkill":             &pb.RemoveSkillRequest{Name: "s"},
		"/lobslaw.v1.SkillService/ActivateSkill":           &pb.ActivateSkillRequest{Name: "s"},
		"/lobslaw.v1.StorageService/AddMount":              &pb.AddMountRequest{},
		"/lobslaw.v1.StorageService/RemoveMount":           &pb.RemoveMountRequest{},
		"/lobslaw.v1.SelfLearningService/ApproveArtefact":  &pb.ApproveArtefactRequest{Id: "a"},
		"/lobslaw.v1.SelfLearningService/DecideRevision":   &pb.DecideRevisionRequest{Id: "a"},
		"/lobslaw.v1.SelfLearningService/ArchiveArtefact":  &pb.ArchiveArtefactRequest{Id: "a"},
		"/lobslaw.v1.SelfLearningService/RestoreArtefact":  &pb.RestoreArtefactRequest{Id: "a"},
		"/lobslaw.v1.SelfLearningService/RollbackArtefact": &pb.RollbackArtefactRequest{Id: "a"},
		"/lobslaw.v1.PlanService/AddCommitment":            &pb.AddCommitmentRequest{},
		"/lobslaw.v1.PlanService/CancelCommitment":         &pb.CancelCommitmentRequest{Id: "c"},
		"/lobslaw.v1.SoulTuneService/PutSoulTune":          &pb.PutSoulTuneRequest{},
		"/lobslaw.v1.SoulTuneService/RollbackSoulTune":     &pb.RollbackSoulTuneRequest{},
	}
	if len(requests) != len(operatorDataGates) {
		t.Fatalf("table covers %d methods, gate has %d", len(requests), len(operatorDataGates))
	}
	for method, req := range requests {
		t.Run(method, func(t *testing.T) {
			h := newGateHarness(t)
			gate := operatorDataGates[method]
			h.allow(gate.action)

			h.n.cfg.Users = nil
			if err := h.call(gateCtx("alice", true), method, req); err == nil {
				t.Fatal("grant without the operator role was admitted")
			}
			h.n.cfg.Users = []config.UserConfig{{ID: "alice", Roles: []string{"operator"}}}

			h2 := newGateHarness(t)
			if err := h2.call(gateCtx("alice", true), method, req); err == nil {
				t.Fatal("role without a policy grant was admitted")
			}
			if err := h2.call(context.Background(), method, req); err == nil {
				t.Fatal("unverified caller admitted")
			}
			if h.calls+h2.calls != 0 {
				t.Fatal("handler ran for a refused call")
			}

			if err := h.call(gateCtx("alice", true), method, req); err != nil {
				t.Fatalf("role and grant refused: %v", err)
			}
			if h.calls != 1 {
				t.Fatalf("handler calls = %d", h.calls)
			}
			if got := h.audited(gate.action); len(got) != 2 {
				t.Fatalf("audit entries = %d, want admitted and completed", len(got))
			}

			err := h2.call(gateCtx("node-1", false), method, req)
			if operatorOnlyMethods[method] {
				if err == nil {
					t.Fatal("node certificate admitted on an operator-only decision")
				}
			} else if err != nil {
				t.Fatalf("node certificate refused: %v", err)
			}
			if len(h2.audited(gate.action)) != 0 {
				t.Fatal("node call was audited as operator data write")
			}
		})
	}
}

func TestOperatorForgetWithoutRequesterNeedsSeparateGrant(t *testing.T) {
	const method = "/lobslaw.v1.MemoryService/Forget"
	h := newGateHarness(t)
	h.allow("memory:forget")
	unscoped := &pb.ForgetRequest{DryRun: true}
	if err := h.call(gateCtx("alice", true), method, unscoped); err == nil {
		t.Fatal("unscoped forget admitted with only memory:forget")
	}
	if err := h.call(gateCtx("alice", true), method, &pb.ForgetRequest{Requester: "user:alice"}); err != nil {
		t.Fatalf("scoped forget refused: %v", err)
	}
	h.allow("memory:forget:all")
	if err := h.call(gateCtx("alice", true), method, unscoped); err != nil {
		t.Fatalf("unscoped forget refused with both grants: %v", err)
	}
	if err := h.call(gateCtx("node-1", false), method, unscoped); err != nil {
		t.Fatalf("node certificate refused: %v", err)
	}
}

func TestOperatorDataGateFailsClosedWithoutAudit(t *testing.T) {
	h := newGateHarness(t)
	h.allow("policy:add_rule")
	h.n.auditLog = nil
	if err := h.call(gateCtx("alice", true), "/lobslaw.v1.PolicyService/AddRule", &pb.AddRuleRequest{}); err == nil || h.calls != 0 {
		t.Fatal("write admitted without an audit sink")
	}
}

func TestOperatorDataGateIgnoresReadsAndOtherServices(t *testing.T) {
	h := newGateHarness(t)
	for _, method := range []string{"/lobslaw.v1.MemoryService/Recall", "/lobslaw.v1.PolicyService/SyncRules", "/lobslaw.v1.AuditService/Query"} {
		if err := h.call(gateCtx("alice", true), method, nil); err != nil {
			t.Fatalf("%s gated: %v", method, err)
		}
	}
}

func TestOperatorAppendIsRefusedEvenWithAGrant(t *testing.T) {
	const method = "/lobslaw.v1.AuditService/Append"
	h := newGateHarness(t)
	h.allow("audit:append")
	if err := h.call(gateCtx("alice", true), method, &pb.AppendRequest{}); err == nil || h.calls != 0 {
		t.Fatal("operator certificate appended an audit entry")
	}
	if err := h.call(context.Background(), method, &pb.AppendRequest{}); err == nil || h.calls != 0 {
		t.Fatal("unverified caller appended an audit entry")
	}
	if err := h.call(gateCtx("node-1", false), method, &pb.AppendRequest{}); err != nil || h.calls != 1 {
		t.Fatalf("node certificate refused: %v", err)
	}
}

func TestOperatorAttributionComesFromTheCertificate(t *testing.T) {
	h := newGateHarness(t)
	imp := &pb.ImportSkillRequest{Name: "s", ImportedBy: "mallory"}
	appr := &pb.ApproveArtefactRequest{Id: "a", ApprovedBy: "mallory"}
	dec := &pb.DecideRevisionRequest{Id: "a", Accept: true, DecidedBy: "mallory"}
	add := &pb.AddCommitmentRequest{Commitment: &pb.AgentCommitment{Owner: "user:mallory"}}
	for _, tc := range []struct {
		method string
		req    any
		got    func() string
	}{
		{"/lobslaw.v1.SkillService/ImportSkill", imp, imp.GetImportedBy},
		{"/lobslaw.v1.SelfLearningService/ApproveArtefact", appr, appr.GetApprovedBy},
		{"/lobslaw.v1.SelfLearningService/DecideRevision", dec, dec.GetDecidedBy},
		{"/lobslaw.v1.PlanService/AddCommitment", add, add.GetCommitment().GetOwner},
	} {
		h.allow(operatorDataGates[tc.method].action)
		if err := h.call(gateCtx("alice", true), tc.method, tc.req); err != nil {
			t.Fatal(err)
		}
		want := "alice"
		if tc.method == "/lobslaw.v1.PlanService/AddCommitment" {
			want = "user:alice"
		}
		if got := tc.got(); got != want {
			t.Fatalf("%s attribution = %q, want the certificate identity", tc.method, got)
		}
	}
	nodeReq := &pb.ApproveArtefactRequest{Id: "a", ApprovedBy: "user:bob"}
	if err := h.call(gateCtx("node-1", false), "/lobslaw.v1.SelfLearningService/ApproveArtefact", nodeReq); err != nil {
		t.Fatal(err)
	}
	if nodeReq.GetApprovedBy() != "user:bob" {
		t.Fatal("node attribution was rewritten")
	}
}
