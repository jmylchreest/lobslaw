package memory

import (
	"errors"
	"strings"

	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// ReviewInboxPlanPrefix reserves a correlation namespace for trusted shadow review admissions.
const ReviewInboxPlanPrefix = "github:review-shadow:"

// ErrReviewInboxRetired means the review work was already admitted and its inbox item has expired.
var ErrReviewInboxRetired = errors.New("review inbox: occurrence already admitted")

func isReviewInbox(item *pb.BotInboxItem) bool {
	return item.GetSender() == "operator" && strings.HasPrefix(item.GetCorrelationId(), ReviewInboxPlanPrefix)
}

func (f *FSM) admitReviewInbox(id string, raw []byte) error {
	return f.batch(func(b *StoreBatch) error {
		// Create lazily for stores that already activated contract 11.
		markers, err := b.tx.CreateBucketIfNotExists([]byte(bucketReviewInboxAdmissions))
		if err != nil {
			return err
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
