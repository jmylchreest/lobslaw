package node

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestWebhookDurableExposureApproval(t *testing.T) {
	for _, budget := range []bool{false, true} {
		name := "exposure"
		if budget {
			name = "budget"
		}
		t.Run(name, func(t *testing.T) {
			calls := new(int)
			n := newWebhookApprovalNode(t, budget, calls)
			channel := config.GatewayChannelConfig{Name: "reviews", SharedSecretRef: "env:WEBHOOK_TEST_SECRET", Scope: "review-only"}
			h, err := n.buildWebhookHandler(channel, compute.Adapt(n.agent))
			if err != nil {
				t.Fatal(err)
			}
			w := webhookTaskRequest(t, h, http.MethodPost, h.PathPrefix(), "secret")
			var waiting struct {
				Status, Reply string
				ApprovalID    string `json:"approval_id"`
				Reason        string `json:"confirmation_reason"`
				Budget        bool   `json:"requires_budget_extension"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &waiting); err != nil {
				t.Fatalf("response %d: %s: %v", w.Code, w.Body, err)
			}
			if w.Code != http.StatusAccepted || waiting.Status != "needs_confirmation" || waiting.ApprovalID == "" || waiting.Reply == "" || *calls != 0 || waiting.Budget != budget {
				t.Fatalf("not a durable pause: status=%d body=%s calls=%d", w.Code, w.Body, *calls)
			}
			if !budget && !strings.Contains(waiting.Reason, "untrusted content") {
				t.Fatalf("not exposure approval: %s", w.Body)
			}
			task := checkWebhookTaskAuthority(t, n, h, waiting.ApprovalID)
			api := n.taskApprovalAPI()
			path := h.PathPrefix() + "?approval_id=" + task.Id
			choice := pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_ONCE
			var extra *pb.TaskBudget
			if budget {
				choice = pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_BUDGET_EXTENSION
				extra = &pb.TaskBudget{ToolCalls: 2}
			}
			if _, err := api.DecideTaskApproval(t.Context(), &pb.DecideTaskApprovalRequest{Id: task.Id, Owner: task.Owner, Revision: task.Revision, Choice: choice, ExtraBudget: extra}); err != nil {
				t.Fatal(err)
			}
			// Rebuilding the handler discards all gateway state; only the checkpoint can resume this work.
			h, err = n.buildWebhookHandler(channel, compute.Adapt(n.agent))
			if err != nil {
				t.Fatal(err)
			}
			w = webhookTaskRequest(t, h, http.MethodGet, path, "secret")
			if budget {
				// A budget extension cannot also approve the exposed outbound invocation.
				if w.Code != http.StatusAccepted {
					t.Fatalf("missing exposure gate after extension: %d %s", w.Code, w.Body)
				}
				got, err := api.GetTaskApproval(t.Context(), &pb.GetTaskApprovalRequest{Id: task.Id, Owner: task.Owner})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := api.DecideTaskApproval(t.Context(), &pb.DecideTaskApprovalRequest{Id: task.Id, Owner: task.Owner, Revision: got.Record.Revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_ONCE}); err != nil {
					t.Fatal(err)
				}
				w = webhookTaskRequest(t, h, http.MethodGet, path, "secret")
			}
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "review complete") || *calls != 1 {
				t.Fatalf("resume failed: %d %s calls=%d", w.Code, w.Body, *calls)
			}
			w = webhookTaskRequest(t, h, http.MethodGet, path, "secret")
			if w.Code != http.StatusOK || *calls != 1 {
				t.Fatalf("replayed invocation: %d %s calls=%d", w.Code, w.Body, *calls)
			}
			if !budget {
				checkNextWebhookApproval(t, n, h, task, calls)
			}

		})
	}
}

func newWebhookApprovalNode(t *testing.T, budget bool, calls *int) *Node {
	t.Helper()
	t.Setenv("WEBHOOK_TEST_SECRET", "secret")
	provider := compute.NewMockProvider(
		compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "source", Name: "source", Arguments: `{}`}}},
		compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "send", Name: "notify", Arguments: `{"message":"reviewed"}`}}},
		compute.MockResponse{Content: "review complete"},
		compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "source-again", Name: "source", Arguments: `{}`}}},
		compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "send-again", Name: "notify", Arguments: `{}`}}},
	)
	n := scheduledContextNode(t, provider)
	memorytest.ActivateContracts(t, n.raft, 10)
	n.cfg.Users = []config.UserConfig{{ID: "alice", Roles: []string{identity.RoleOperator}}}
	if budget {
		n.cfg.Compute.Limits.MaxToolCallsPerTurn = 1
	}
	backend, err := memory.NewTaskApprovalStore(n.raft, n.store)
	if err != nil {
		t.Fatal(err)
	}
	n.taskApprovals = &taskApprovalServer{n: n, store: backend}

	for _, tool := range []*types.ToolDef{
		{Name: "source", Path: compute.BuiltinScheme + "source", OutputUntrusted: new(true), RiskTier: types.RiskReversible},
		{Name: "notify", Path: compute.BuiltinScheme + "notify", RiskTier: types.RiskCommunicating},
	} {
		if err := n.toolRegistry.Register(tool); err != nil {
			t.Fatal(err)
		}
	}
	if err := n.builtinsRegistry.Register("source", func(context.Context, map[string]string) ([]byte, int, error) { return []byte("external diff"), 0, nil }); err != nil {
		t.Fatal(err)
	}
	if err := n.builtinsRegistry.Register("notify", func(ctx context.Context, _ map[string]string) ([]byte, int, error) {
		id, ok := turn.IdentityFrom(ctx)
		if !ok || id.UserID != "webhook:reviews" || id.Scope != "review-only" || len(id.Roles) != 0 {
			t.Errorf("webhook gained authority: %+v", id)
		}
		*calls++
		return []byte("sent"), 0, nil
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func checkNextWebhookApproval(t *testing.T, n *Node, h *gateway.WebhookHandler, task *pb.TaskApprovalRecord, calls *int) {
	t.Helper()
	api := n.taskApprovalAPI()
	w := webhookTaskRequest(t, h, http.MethodPost, h.PathPrefix(), "secret")
	var next struct {
		ID string `json:"approval_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &next); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusAccepted || next.ID == task.Id || *calls != 1 {
		t.Fatalf("approval leaked to next invocation: %d %s calls=%d", w.Code, w.Body, *calls)
	}
	got, err := api.GetTaskApproval(t.Context(), &pb.GetTaskApprovalRequest{Id: next.ID, Owner: task.Owner})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := api.DecideTaskApproval(t.Context(), &pb.DecideTaskApprovalRequest{Id: next.ID, Owner: task.Owner, Revision: got.Record.Revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_DENY}); err != nil {
		t.Fatal(err)
	}
	w = webhookTaskRequest(t, h, http.MethodGet, h.PathPrefix()+"?approval_id="+next.ID, "secret")
	if w.Code != http.StatusConflict || *calls != 1 {
		t.Fatalf("denied task ran: %d %s", w.Code, w.Body)
	}
}

func checkWebhookTaskAuthority(t *testing.T, n *Node, h *gateway.WebhookHandler, id string) *pb.TaskApprovalRecord {
	t.Helper()
	api := n.taskApprovalAPI()
	list, err := api.ListTaskApproval(t.Context(), &pb.ListTaskApprovalRequest{Owner: "user:alice"})
	if err != nil || len(list.Records) != 1 {
		t.Fatalf("owner cannot discover approval: %v %v", list, err)
	}
	task := list.Records[0]
	if task.Id != id || task.Actor != "user:webhook:reviews" || task.Owner != "user:alice" {
		t.Fatalf("wrong authority: %v", task)
	}
	if task.Operation.Grantable || len(task.Operation.Labels) != 0 {
		t.Fatal("webhook offered reusable grants")
	}
	if _, err := api.DecideTaskApproval(t.Context(), &pb.DecideTaskApprovalRequest{Id: task.Id, Owner: task.Owner, Revision: task.Revision, Choice: pb.TaskApprovalChoice_TASK_APPROVAL_CHOICE_OPERATION}); err == nil {
		t.Fatal("webhook minted an operation grant")
	}
	path := h.PathPrefix() + "?approval_id=" + task.Id
	if w := webhookTaskRequest(t, h, http.MethodGet, path, "wrong"); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong secret read outcome: %d", w.Code)
	}
	other, err := n.buildWebhookHandler(config.GatewayChannelConfig{Name: "other", SharedSecretRef: "env:WEBHOOK_TEST_SECRET"}, compute.Adapt(n.agent))
	if err != nil {
		t.Fatal(err)
	}
	if w := webhookTaskRequest(t, other, http.MethodGet, other.PathPrefix()+"?approval_id="+task.Id, "secret"); w.Code != http.StatusNotFound {
		t.Fatalf("other webhook read outcome: %d %s", w.Code, w.Body)
	}
	return task
}

func webhookTaskRequest(t *testing.T, handler http.Handler, method, path, secret string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader("review diff"))
	r.Header.Set("Authorization", "Bearer "+secret)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}
