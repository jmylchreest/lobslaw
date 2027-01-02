package memory

import (
	"errors"
	"slices"
	"strings"

	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// ReviewInboxPlanPrefix reserves a correlation namespace for trusted shadow review admissions.
const ReviewInboxPlanPrefix = "github:review-shadow:"

// ShadowReviewRestrictions is the native dispatcher's read-only tool ceiling.
func ShadowReviewRestrictions() *pb.WorkRestrictions {
	return &pb.WorkRestrictions{Ceilings: []*pb.ToolCeiling{{Allow: []string{"skill_view", "current_time", "github_file", "github_pull_request", "github_pull_request_diff", "github_pull_request_reviews", "github_pull_request_comments", "github_pull_request_commits", "github_pull_request_timeline", "github_check_runs", "github_combined_status", "github_compare"}}}}
}

// One restrictive ceiling bounds the intersection even if other ceilings are wider.
func shadowReviewReadOnly(restrictions *pb.WorkRestrictions) bool {
	allowed := ShadowReviewRestrictions().Ceilings[0].Allow
	return slices.ContainsFunc(restrictions.GetCeilings(), func(c *pb.ToolCeiling) bool {
		return len(c.GetAllow()) > 0 && !slices.ContainsFunc(c.Allow, func(name string) bool {
			return !slices.Contains(allowed, name)
		})
	})
}

// ErrReviewInboxRetired means the review work was already admitted and its inbox item has expired.
var ErrReviewInboxRetired = errors.New("review inbox: occurrence already admitted")

func isReviewInbox(item *pb.BotInboxItem) bool {
	return item.GetSender() == "operator" && strings.HasPrefix(item.GetCorrelationId(), ReviewInboxPlanPrefix)
}

func (f *FSM) admitReviewInbox(id string, raw []byte) error {
	return f.batch(func(b *StoreBatch) error {
		markers := b.tx.Bucket([]byte(bucketReviewInboxAdmissions))
		if markers == nil {
			return errors.New("review inbox: admission bucket missing")
		}
		if markers.Get([]byte(id)) != nil {
			return ErrReviewInboxRetired
		}
		if err := b.Put(bucketReviewInboxAdmissions, id, []byte{1}); err != nil {
			return err
		}
		return b.Put(BucketBotInbox, id, raw)
	})
}

// ValidateInboxDraft applies the queue's admission validation without changing the draft.
func ValidateInboxDraft(item *pb.BotInboxItem) error {
	if item == nil {
		return errors.New("inbox: item required")
	}
	return validateInboxItem(proto.Clone(item).(*pb.BotInboxItem))
}

// ReviewInboxAdmitted reports whether the replicated queue has ever admitted this occurrence.
func (s *InboxService) ReviewInboxAdmitted(recipient, id string) (bool, error) {
	var admitted bool
	err := s.store.view(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(bucketReviewInboxAdmissions))
		admitted = b != nil && b.Get([]byte(inboxKey(recipient, id))) != nil
		return nil
	})
	return admitted, err
}
