package node

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestServiceInboxAdmissionResumeAndConnectorIsolation(t *testing.T) {
	n, requests, _ := newAudienceHandoffNode(t, "resume_approval")
	memorytest.ActivateContracts(t, n.raft, 8)
	n.cfg.Users[0].Roles = []string{"operator"}
	const serviceToken = "integration-service-token-at-least-thirty-two-bytes"
	n.cfg.ChannelSecretResolver = func(string) (string, error) { return serviceToken, nil }
	n.gatewaySrv = gateway.NewServer(gateway.RESTConfig{Bots: n.botSvc, Inbox: n.inboxSvc, RequireAuth: true}, nil)
	services := []config.GatewayServiceConfig{{Name: "ops-runner", TokenRef: "env:TEST_SERVICE", MayPost: []string{"worker"}, Kinds: []string{"fyi", "task"}}}
	if err := n.ReloadGatewayServices(services); err != nil {
		t.Fatal(err)
	}
	handler := n.gatewaySrv.Handler()
	req := httptest.NewRequest("POST", "/v1/bots/worker/inbox", strings.NewReader(`{"kind":"fyi","body":"Read PRs","subject":"`+strings.Repeat("x", memory.MaxInboxSubject+1)+`"}`))
	req.Header.Set("Authorization", "Bearer "+serviceToken)
	out := httptest.NewRecorder()
	handler.ServeHTTP(out, req)
	if out.Code != http.StatusCreated {
		t.Fatalf("post: %d %s", out.Code, out.Body.String())
	}
	var receipt struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(out.Body.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	item, err := n.inboxSvc.Get(t.Context(), "worker", receipt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !turn.IsServiceInbox(item) || len(item.Subject) != memory.MaxInboxSubject {
		t.Fatalf("unbounded or misattributed service item: %v", item)
	}
	if err := n.drainOneInboxItem(t.Context(), "worker"); err != nil {
		t.Fatal(err)
	}
	item, err = n.inboxSvc.Get(t.Context(), "worker", item.Id)
	if err != nil {
		t.Fatal(err)
	}
	task, err := n.taskApprovalAPI().GetTaskApproval(t.Context(), &pb.GetTaskApprovalRequest{Id: item.TaskId, Owner: "user:alice"})
	if err != nil {
		t.Fatal(err)
	}
	if !turn.IsServiceInbox(item) || item.RequestedBy != "service:ops-runner" || task.Record.Owner != "user:alice" || task.Record.Actor != "bot:worker" {
		t.Fatalf("admission changed attribution: %v / %v", item, task.Record)
	}
	assertServiceTaskCheckpoint(t, n, task.Record)
	if _, err := n.taskApprovalAPI().DecideTaskApproval(t.Context(), &pb.DecideTaskApprovalRequest{Id: task.Record.Id, Owner: "user:alice", Revision: task.Record.Revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_ONCE}); err != nil {
		t.Fatal(err)
	}
	if err := n.resumeTeamTasks(t.Context(), "worker"); err != nil {
		t.Fatal(err)
	}
	item, err = n.inboxSvc.Get(t.Context(), "worker", item.Id)
	if err != nil {
		t.Fatal(err)
	}
	completed, err := n.taskApprovalAPI().GetTaskApproval(t.Context(), &pb.GetTaskApprovalRequest{Id: item.TaskId, Owner: "user:alice"})
	if err != nil {
		t.Fatal(err)
	}
	if item.Status != pb.InboxStatus_INBOX_STATUS_DONE || !turn.IsServiceInbox(item) || requests.Load() != 0 {
		t.Fatalf("resumed work lost attribution or read connector: %v, requests=%d", item, requests.Load())
	}
	assertAudienceReceipt(t, completed.Record.Receipts, true)
	if err := n.ReloadGatewayServices(nil); err != nil {
		t.Fatal(err)
	}
	refused := httptest.NewRecorder()
	handler.ServeHTTP(refused, req.Clone(t.Context()))
	if refused.Code != http.StatusForbidden {
		t.Fatal("removed token survived node reload")
	}
	assertServiceInboxOwnerViewAndRead(t, n, item)
}

func assertServiceInboxOwnerViewAndRead(t *testing.T, n *Node, item *pb.BotInboxItem) {
	t.Helper()
	ops := console.New(console.Config{Bots: n.botSvc, Inbox: n.inboxSvc})
	view, err := ops.InboxItem(t.Context(), &types.Claims{UserID: "alice"}, "worker", item.Id)
	if err != nil || view.Sender != "service:ops-runner" || view.RequestedBy != view.Sender {
		t.Fatalf("owner console attribution: %v %v", view, err)
	}
	if _, err := ops.InboxItem(t.Context(), &types.Claims{UserID: "bob"}, "worker", item.Id); err == nil {
		t.Fatal("service item became visible to another owner")
	}
	read, ok := n.builtinsRegistry.Get("inbox_read")
	if !ok {
		t.Fatal("inbox_read missing")
	}
	ctx := turn.WithIdentity(turn.WithProvenance(t.Context(), turn.ProvenanceClean), turn.Identity{Principal: identity.Bot("worker"), BotID: "worker"})
	if _, code, err := read(ctx, map[string]string{"id": item.Id}); err != nil || code != 0 {
		t.Fatalf("inbox read: %d %v", code, err)
	}
	if !turn.ExposureFrom(ctx) {
		t.Fatal("reading service content did not expose the turn")
	}
}

func assertServiceTaskCheckpoint(t *testing.T, n *Node, task *pb.TaskApprovalRecord) {
	t.Helper()
	raw, err := n.store.Get(memory.BucketTaskApprovals, task.Id)
	if err != nil {
		t.Fatal(err)
	}
	var saved pb.TaskApprovalRecord
	if err := proto.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	claims := saved.GetContinuation().GetClaims()
	if claims.GetUserId() != "bot:worker" || len(claims.GetRoles()) != 0 || claims.GetScope() != "" {
		t.Fatalf("task borrowed owner authority: %v, task=%v", claims, task)
	}
	if !task.UntrustedExposure || !saved.GetContinuation().GetUntrustedExposure() || !saved.GetContinuation().GetSharedConversation() {
		t.Fatal("task lost service restrictions at pause")
	}
}
