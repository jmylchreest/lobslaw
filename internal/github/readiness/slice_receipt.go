package readiness

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/memory"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// Missing-list markers for a failed recheck or an unfinished task.
const (
	MissingRecheckMoved       = "recheck:head-or-base-moved"
	MissingRecheckUnavailable = "recheck:unavailable"
	MissingTaskIncomplete     = "task:not-completed"
)

// ErrTaskNotTerminal means the task is still running or paused, so no receipt may be written yet.
var ErrTaskNotTerminal = errors.New("readiness: task is not terminal")

// ErrTaskMismatch means the task record does not belong to the plan's owner.
var ErrTaskMismatch = errors.New("readiness: task does not belong to the plan's owner")

// ErrDispatchMismatch means the trusted dispatch does not name this plan and task.
var ErrDispatchMismatch = errors.New("readiness: dispatch does not match the plan and task")

// ErrPlannedSlices means the planned slice set is empty, too large, malformed or lacks the plan's own slice.
var ErrPlannedSlices = errors.New("readiness: invalid planned slice set")

// Dispatch is the durable inbox association, read by the caller from the inbox item's trusted metadata and never from model output.
type Dispatch struct {
	InboxID string
	TaskID  string
	PlanID  string
	Attempt uint32
}

// Recheck is the pull request's head and base re-read after the task finished; empty means it could not be read.
type Recheck struct {
	HeadSHA string
	BaseSHA string
}

// SliceReceipt decides COMPLETE, PARTIAL or UNCERTAIN for one slice from the task record's trusted receipts and the final recheck; the inbox ID comes only from dispatch.
func SliceReceipt(plan Plan, task *pb.TaskApprovalRecord, recheck Recheck, dispatch Dispatch, now time.Time) (*pb.ReviewReceipt, error) {
	if err := plan.Validate(); err != nil {
		return nil, err
	}
	if task == nil || task.GetId() == "" || task.GetOwner() != plan.Key.Owner {
		return nil, ErrTaskMismatch
	}
	if dispatch.InboxID == "" || dispatch.TaskID != task.GetId() || dispatch.PlanID != plan.SliceID || dispatch.Attempt != plan.Attempt {
		return nil, ErrDispatchMismatch
	}
	state := task.GetState()
	switch state {
	case pb.TaskApprovalState_TASK_APPROVAL_STATE_COMPLETED, pb.TaskApprovalState_TASK_APPROVAL_STATE_OUTCOME_UNKNOWN,
		pb.TaskApprovalState_TASK_APPROVAL_STATE_DENIED, pb.TaskApprovalState_TASK_APPROVAL_STATE_CANCELLED, pb.TaskApprovalState_TASK_APPROVAL_STATE_EXPIRED:
	default:
		return nil, ErrTaskNotTerminal
	}
	cov := CoverageFromTask(plan, task)
	missing := slices.Clone(cov.Missing)
	status := pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_PARTIAL
	switch {
	case cov.Uncertain || state == pb.TaskApprovalState_TASK_APPROVAL_STATE_OUTCOME_UNKNOWN:
		status = pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_UNCERTAIN
	case state != pb.TaskApprovalState_TASK_APPROVAL_STATE_COMPLETED || !hasFinalAnswer(task.GetTranscript()):
		missing = append(missing, MissingTaskIncomplete)
	default:
		switch {
		case recheck.HeadSHA == "" || recheck.BaseSHA == "":
			missing = append(missing, MissingRecheckUnavailable)
		case recheck.HeadSHA != plan.Key.Head || recheck.BaseSHA != plan.Key.Base:
			missing = append(missing, MissingRecheckMoved)
		}
		if len(missing) == 0 {
			status = pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE
		}
	}
	k := plan.ReviewKey()
	return &pb.ReviewReceipt{
		Owner: k.Owner, BotId: k.BotID, Repository: k.Repository, PrNumber: k.PRNumber, HeadSha: k.HeadSHA, BaseSha: k.BaseSHA,
		ProfileSkill: k.ProfileSkill, ProfileVersion: k.ProfileVersion, ResponsibilityRevision: plan.Revision,
		SliceId: plan.SliceID, Perspective: plan.Perspective, Status: status,
		CoveredPaths: cov.Covered, MissingPaths: missing, TaskId: task.GetId(), InboxId: dispatch.InboxID, TaskRestartCount: uint32(len(task.GetRestarts())), ReceiptCallIds: cov.CallIDs,
		RecheckHeadSha: recheck.HeadSHA, RecheckBaseSha: recheck.BaseSHA, CreatedAt: timestamppb.New(now),
	}, nil
}

// ReceiptStore is the part of memory.ReviewStateStore that the receipt writer needs.
type ReceiptStore interface {
	PutReceipt(ctx context.Context, in *pb.ReviewReceipt) (*pb.ReviewReceipt, error)
	Receipts(ctx context.Context, key memory.ReviewKey) iter.Seq2[*pb.ReviewReceipt, error]
}

var _ ReceiptStore = (*memory.ReviewStateStore)(nil)

// WriteSliceReceipt stores the slice receipt, then the head-complete marker once every planned slice is COMPLETE; both are create-if-absent, so the first record stands.
func WriteSliceReceipt(ctx context.Context, store ReceiptStore, plan Plan, planned []string, task *pb.TaskApprovalRecord, recheck Recheck, dispatch Dispatch, now time.Time) (*pb.ReviewReceipt, error) {
	planned, err := plannedSet(plan, planned)
	if err != nil {
		return nil, err
	}
	receipt, err := SliceReceipt(plan, task, recheck, dispatch, now)
	if err != nil {
		return nil, err
	}
	stored, err := store.PutReceipt(ctx, receipt)
	if err != nil {
		return nil, fmt.Errorf("readiness: store slice receipt: %w", err)
	}
	if stored.GetStatus() != pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE {
		return stored, nil
	}
	key := plan.ReviewKey()
	all, err := ReceiptsOf(store.Receipts(ctx, key))
	if err != nil {
		return nil, fmt.Errorf("readiness: read receipts: %w", err)
	}
	if slices.ContainsFunc(all, headMarker) {
		return stored, nil
	}
	if _, ok := HeadReviewed(key, planned, all); !ok {
		return stored, nil
	}
	marker := &pb.ReviewReceipt{
		Owner: key.Owner, BotId: key.BotID, Repository: key.Repository, PrNumber: key.PRNumber, HeadSha: key.HeadSHA, BaseSha: key.BaseSHA,
		ProfileSkill: key.ProfileSkill, ProfileVersion: key.ProfileVersion, ResponsibilityRevision: plan.Revision,
		SliceId: HeadCompleteSlice, Perspective: HeadCompletePerspective, Status: pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE,
		CoveredPaths: planned, RecheckHeadSha: key.HeadSHA, RecheckBaseSha: key.BaseSHA, CreatedAt: timestamppb.New(now),
	}
	if _, err := store.PutReceipt(ctx, marker); err != nil {
		return nil, fmt.Errorf("readiness: store head-complete marker: %w", err)
	}
	return stored, nil
}

// plannedSet returns the planned IDs sorted and unique; it must be bounded, hold only plan-shaped IDs and include the plan's own slice.
func plannedSet(plan Plan, planned []string) ([]string, error) {
	out := slices.Clone(planned)
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) == 0 || len(out) > MaxPlanSlices || !slices.Contains(out, plan.SliceID) {
		return nil, ErrPlannedSlices
	}
	if slices.ContainsFunc(out, func(id string) bool { return !validSliceID(id) }) {
		return nil, ErrPlannedSlices
	}
	return out, nil
}

// validSliceID accepts only the exact shape computeID produces, so the reserved marker ID can never be planned.
func validSliceID(id string) bool {
	rest, ok := strings.CutPrefix(id, sliceIDPrefix)
	return ok && len(rest) == 2*sliceIDHashBytes && strings.Trim(rest, "0123456789abcdef") == ""
}
