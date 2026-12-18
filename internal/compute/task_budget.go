package compute

import pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"

// TaskBudgetProto encodes the policy used by the initial inbox execution.
func TaskBudgetProto(c BudgetCaps) *pb.TaskBudget {
	return &pb.TaskBudget{ToolCalls: int32(c.MaxToolCalls), SpendUsd: c.MaxSpendUSD, EgressBytes: c.MaxEgressBytes}
}

// TaskBudgetCaps decodes a stored task budget policy.
func TaskBudgetCaps(b *pb.TaskBudget) BudgetCaps {
	return BudgetCaps{MaxToolCalls: int(b.GetToolCalls()), MaxSpendUSD: b.GetSpendUsd(), MaxEgressBytes: b.GetEgressBytes()}
}

// Approved limits apply to this task, but a newly tightened operator policy
// triggers another bounded approval instead of silently retaining older limits.
func effectiveTaskBudget(current BudgetCaps, r *pb.TaskApprovalRecord) BudgetCaps {
	old, limits := r.BudgetPolicy, r.BudgetLimits
	if limits == nil {
		return current
	}
	out := TaskBudgetCaps(limits)
	if current.MaxToolCalls > 0 && (old.GetToolCalls() == 0 || current.MaxToolCalls < int(old.GetToolCalls())) {
		out.MaxToolCalls = current.MaxToolCalls
	}
	if current.MaxSpendUSD > 0 && (old.GetSpendUsd() == 0 || current.MaxSpendUSD < old.GetSpendUsd()) {
		out.MaxSpendUSD = current.MaxSpendUSD
	}
	if current.MaxEgressBytes > 0 && (old.GetEgressBytes() == 0 || current.MaxEgressBytes < old.GetEgressBytes()) {
		out.MaxEgressBytes = current.MaxEgressBytes
	}
	return out
}
