package readiness

import (
	"context"
	"errors"
	"fmt"
	"slices"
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

// Recheck is the pull request's head and base re-read after the task finished; empty means it could not be read.
type Recheck struct {
	HeadSHA string
	BaseSHA string
}

// SliceReceipt decides COMPLETE, PARTIAL or UNCERTAIN for one slice from the task record's trusted receipts and the final recheck.
func SliceReceipt(plan Plan, task *pb.TaskApprovalRecord, recheck Recheck, inboxID string, now time.Time) (*pb.ReviewReceipt, error) {
	if err := plan.Validate(); err != nil {
		return nil, err
	}
	if task == nil || task.GetId() == "" || task.GetOwner() != plan.Key.Owner {
		return nil, ErrTaskMismatch
	}
	state := task.GetState()
	switch state {
	case pb.TaskApprovalState_TASK_APPROVAL_STATE_COMPLETED, pb.TaskApprovalState_TASK_APPROVAL_STATE_OUTCOME_UNKNOWN,
		pb.TaskApprovalState_TASK_APPROVAL_STATE_DENIED, pb.TaskApprovalState_TASK_APPROVAL_STATE_CANCELLED, pb.TaskApprovalState_TASK_APPROVAL_STATE_EXPIRED:
	default:
		return nil, ErrTaskNotTerminal
	}
	cov := CoverageFromTask(plan, slices.Values(task.GetReceipts()))
	missing := slices.Clone(cov.Missing)
	status := pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_PARTIAL
	switch {
	case cov.Uncertain || state == pb.TaskApprovalState_TASK_APPROVAL_STATE_OUTCOME_UNKNOWN:
		status = pb.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_UNCERTAIN
	case state != pb.TaskApprovalState_TASK_APPROVAL_STATE_COMPLETED:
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
		CoveredPaths: cov.Covered, MissingPaths: missing, TaskId: task.GetId(), InboxId: inboxID, ReceiptCallIds: cov.CallIDs,
		RecheckHeadSha: recheck.HeadSHA, RecheckBaseSha: recheck.BaseSHA, CreatedAt: timestamppb.New(now),
	}, nil
}

// ReceiptStore is the write half of memory.ReviewStateStore that the receipt writer needs.
type ReceiptStore interface {
	PutReceipt(ctx context.Context, in *pb.ReviewReceipt) (*pb.ReviewReceipt, error)
}

var _ ReceiptStore = (*memory.ReviewStateStore)(nil)

// WriteSliceReceipt builds and stores the slice receipt; storage is create-if-absent, so the first receipt for a slice stands.
func WriteSliceReceipt(ctx context.Context, store ReceiptStore, plan Plan, task *pb.TaskApprovalRecord, recheck Recheck, inboxID string, now time.Time) (*pb.ReviewReceipt, error) {
	receipt, err := SliceReceipt(plan, task, recheck, inboxID, now)
	if err != nil {
		return nil, err
	}
	stored, err := store.PutReceipt(ctx, receipt)
	if err != nil {
		return nil, fmt.Errorf("readiness: store slice receipt: %w", err)
	}
	return stored, nil
}
