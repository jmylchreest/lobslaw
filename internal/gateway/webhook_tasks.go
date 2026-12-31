package gateway

import (
	"encoding/json"
	"net/http"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func (h *WebhookHandler) taskOutcome(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("approval_id")
	if id == "" {
		http.Error(w, "approval_id required", http.StatusBadRequest)
		return
	}
	ctx, stop := startResponsiveness(r.Context(), nil, ResponsivenessConfig{HardTimeout: h.cfg.HardTimeout})
	defer stop()
	task, err := h.cfg.TaskOutcome(ctx, id)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			http.NotFound(w, r)
			return
		}
		h.log.Error("webhook: outcome error", "approval_id", id, "err", err)
		http.Error(w, "outcome unavailable; poll again rather than repeating the POST", http.StatusServiceUnavailable)
		return
	}
	h.writeTask(w, task)
}

func (h *WebhookHandler) writeTask(w http.ResponseWriter, task *pb.TaskApprovalRecord) {
	out := map[string]any{"turn_id": task.TurnId, "approval_id": task.Id, "reply": task.Result}
	code := http.StatusAccepted
	switch task.State {
	case pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING:
		out["status"] = "needs_confirmation"
		out["needs_confirmation"] = true
		summary, _, hidden := sharedTaskText(task.GetOperation())
		if hidden {
			summary += "\n" + hiddenTaskNote
		}
		out["confirmation_reason"] = summary
		out["requires_budget_extension"] = task.GetOperation().GetRequiresBudgetExtension()
		out["reply"] = "Confirmation required: " + summary
	case pb.TaskApprovalState_TASK_APPROVAL_STATE_COMPLETED:
		out["status"] = "completed"
		code = http.StatusOK
	case pb.TaskApprovalState_TASK_APPROVAL_STATE_DENIED, pb.TaskApprovalState_TASK_APPROVAL_STATE_EXPIRED, pb.TaskApprovalState_TASK_APPROVAL_STATE_CANCELLED, pb.TaskApprovalState_TASK_APPROVAL_STATE_OUTCOME_UNKNOWN:
		out["status"] = task.State.String()
		code = http.StatusConflict
	default:
		out["status"] = "running"
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	// A failed response write means the caller disconnected; durable results remain retrievable.
	_ = json.NewEncoder(w).Encode(out)
}
