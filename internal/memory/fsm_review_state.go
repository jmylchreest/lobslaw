package memory

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"

	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func isReviewPayload(entry *lobslawv1.LogEntry) bool {
	_, _, ok := reviewBucketAndPayload(entry)
	return ok
}

// reviewBucketAndPayload maps a review payload to its bucket; ok is false for any other payload.
func reviewBucketAndPayload(entry *lobslawv1.LogEntry) (bucket string, payload proto.Message, ok bool) {
	switch p := entry.Payload.(type) {
	case *lobslawv1.LogEntry_ReviewResponsibility:
		return BucketReviewResponsibilities, p.ReviewResponsibility, true
	case *lobslawv1.LogEntry_ReviewObservation:
		return BucketReviewObservations, p.ReviewObservation, true
	case *lobslawv1.LogEntry_ReviewReceipt:
		return BucketReviewReceipts, p.ReviewReceipt, true
	case *lobslawv1.LogEntry_ReviewDecision:
		return BucketReviewDecisions, p.ReviewDecision, true
	case *lobslawv1.LogEntry_ReviewPostIntent:
		return BucketReviewPosts, p.ReviewPostIntent, true
	}
	return "", nil, false
}

// applyReviewState applies one review payload; the entry ID must equal the key derived from the payload.
func (f *FSM) applyReviewState(entry *lobslawv1.LogEntry) error {
	switch p := entry.Payload.(type) {
	case *lobslawv1.LogEntry_ReviewResponsibility:
		return f.applyReviewResponsibility(entry, p.ReviewResponsibility)
	case *lobslawv1.LogEntry_ReviewObservation:
		return f.applyReviewCreate(entry, BucketReviewObservations, reviewObservationKey(p.ReviewObservation), p.ReviewObservation, validateReviewObservation(p.ReviewObservation), nil)
	case *lobslawv1.LogEntry_ReviewReceipt:
		return f.applyReviewReceipt(entry, p.ReviewReceipt)
	case *lobslawv1.LogEntry_ReviewDecision:
		return f.applyReviewDecision(entry, p.ReviewDecision)
	case *lobslawv1.LogEntry_ReviewPostIntent:
		return f.applyReviewPostIntent(entry, p.ReviewPostIntent)
	}
	return fmt.Errorf("%w: not a review payload", ErrReviewInvalid)
}

func requireReviewOp(entry *lobslawv1.LogEntry, key string, want lobslawv1.LogOp) error {
	if entry.Op != want {
		return reviewInvalid("%v is not allowed for this record, want %v", entry.Op, want)
	}
	if entry.Id != key {
		return reviewInvalid("entry id does not match the record key")
	}
	return nil
}

// applyReviewCreate stores a record once; extra, when set, writes alongside it in the same transaction.
func (f *FSM) applyReviewCreate(entry *lobslawv1.LogEntry, bucket, key string, rec proto.Message, valid error, extra func(*StoreBatch) error) error {
	if err := errors.Join(valid, requireReviewOp(entry, key, lobslawv1.LogOp_LOG_OP_PUT)); err != nil {
		return err
	}
	if _, err := f.store.Get(bucket, key); err == nil {
		return nil
	} else if !IsNotFound(err) {
		return err
	}
	raw, err := proto.Marshal(rec)
	if err != nil {
		return fmt.Errorf("marshal %s payload: %w", bucket, err)
	}
	if extra == nil {
		return f.put(bucket, key, raw)
	}
	return f.batch(func(b *StoreBatch) error {
		if err := b.Put(bucket, key, raw); err != nil {
			return err
		}
		return extra(b)
	})
}

// applyReviewDecision appends only for a live responsibility with the same owner and bot.
func (f *FSM) applyReviewDecision(entry *lobslawv1.LogEntry, rec *lobslawv1.ReviewDecision) error {
	key := reviewDecisionKey(rec)
	if err := errors.Join(validateReviewDecision(rec), requireReviewOp(entry, key, lobslawv1.LogOp_LOG_OP_PUT)); err != nil {
		return err
	}
	current, err := f.currentReviewResponsibility(rec.ResponsibilityId)
	if err != nil {
		return err
	}
	if current == nil || current.Owner != rec.Owner || current.BotId != rec.BotId {
		return fmt.Errorf("%w: no live review responsibility %s for this owner and bot", ErrClaimConflict, rec.ResponsibilityId)
	}
	raw, err := proto.Marshal(rec)
	if err != nil {
		return fmt.Errorf("marshal %s payload: %w", BucketReviewDecisions, err)
	}
	prefix := []byte(reviewDecisionPrefix(rec.ResponsibilityId))
	return f.batch(func(b *StoreBatch) error {
		if err := b.Put(BucketReviewDecisions, key, raw); err != nil {
			return err
		}
		return pruneReviewDecisions(b.tx.Bucket([]byte(BucketReviewDecisions)), prefix)
	})
}

// pruneReviewDecisions deletes the oldest keys under prefix beyond the retention bound.
func pruneReviewDecisions(bkt *bolt.Bucket, prefix []byte) error {
	count := 0
	c := bkt.Cursor()
	for k, _ := c.Seek(prefix); k != nil && bytes.HasPrefix(k, prefix); k, _ = c.Next() {
		count++
	}
	for ; count > MaxReviewDecisionsPerResponsibility; count-- {
		k, _ := c.Seek(prefix)
		if err := c.Delete(); err != nil {
			return fmt.Errorf("prune %s/%s: %w", BucketReviewDecisions, k, err)
		}
	}
	return nil
}

func (f *FSM) currentReviewResponsibility(id string) (*lobslawv1.ReviewResponsibility, error) {
	raw, err := f.store.Get(BucketReviewResponsibilities, id)
	if err != nil {
		if IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	var current lobslawv1.ReviewResponsibility
	if err := proto.Unmarshal(raw, &current); err != nil {
		return nil, fmt.Errorf("decode current review responsibility %s: %w", id, err)
	}
	return &current, nil
}

// applyReviewResponsibility is CAS on revision: CLAIM creates at 0 or updates, DELETE leaves a tombstone; owner and bot never change.
func (f *FSM) applyReviewResponsibility(entry *lobslawv1.LogEntry, rec *lobslawv1.ReviewResponsibility) error {
	if rec == nil || entry.Id != rec.Id || !reviewIDPattern.MatchString(rec.Id) {
		return reviewInvalid("entry id does not match the responsibility")
	}
	if entry.ExpectedRevision == nil {
		return fmt.Errorf("%s/%s: expected_revision is required", BucketReviewResponsibilities, entry.Id)
	}
	expected := entry.GetExpectedRevision()
	current, err := f.currentReviewResponsibility(entry.Id)
	if err != nil {
		return err
	}
	if err := f.checkReviewResponsibilityNotRetired(entry.Id); err != nil {
		return err
	}
	switch entry.Op {
	case lobslawv1.LogOp_LOG_OP_CLAIM:
		if err := validateReviewResponsibility(rec); err != nil {
			return err
		}
		if err := f.checkReviewResponsibilityCas(current, rec, expected); err != nil {
			return err
		}
		next := proto.Clone(rec).(*lobslawv1.ReviewResponsibility)
		next.Revision = expected + 1
		raw, err := proto.Marshal(next)
		if err != nil {
			return fmt.Errorf("marshal %s payload: %w", BucketReviewResponsibilities, err)
		}
		change, err := f.reviewModeChange(current, next)
		if err != nil {
			return err
		}
		if change == nil {
			return f.put(BucketReviewResponsibilities, entry.Id, raw)
		}
		return f.batch(func(b *StoreBatch) error {
			if err := b.Put(BucketReviewResponsibilities, entry.Id, raw); err != nil {
				return err
			}
			return appendReviewModeChange(b, change)
		})
	case lobslawv1.LogOp_LOG_OP_DELETE:
		if current == nil {
			return fmt.Errorf("%w: review responsibility %s missing", ErrClaimConflict, entry.Id)
		}
		if err := checkReviewResponsibilityOwner(current, rec, expected); err != nil {
			return err
		}
		return f.retireReviewResponsibility(current)
	}
	return reviewInvalid("%v is not allowed for a responsibility", entry.Op)
}

// checkReviewResponsibilityNotRetired is a point lookup, so the cost does not grow with retired records.
func (f *FSM) checkReviewResponsibilityNotRetired(id string) error {
	if _, err := f.store.Get(BucketReviewResponsibilitiesRetired, id); err == nil {
		return fmt.Errorf("%w: review responsibility %s is retired", ErrClaimConflict, id)
	} else if !IsNotFound(err) {
		return err
	}
	return nil
}

// retireReviewResponsibility moves the record to the retired bucket and drops its decisions in one transaction; from contract 12 it also counts the owner's retirement, and from 14 it drops the mode history.
func (f *FSM) retireReviewResponsibility(current *lobslawv1.ReviewResponsibility) error {
	raw, err := proto.Marshal(&lobslawv1.ReviewResponsibility{Id: current.Id, Owner: current.Owner, BotId: current.BotId, Revision: current.Revision})
	if err != nil {
		return fmt.Errorf("marshal %s record: %w", BucketReviewResponsibilitiesRetired, err)
	}
	counted, err := f.reviewRetirementActive()
	if err != nil {
		return err
	}
	var count []byte
	if counted {
		retired, err := f.retiredCount(current.Owner)
		if err != nil {
			return err
		}
		count = binary.BigEndian.AppendUint64(nil, retired+1)
	}
	historic, err := f.reviewHistoryActive()
	if err != nil {
		return err
	}
	return f.batch(func(b *StoreBatch) error {
		if historic {
			if err := b.DeletePrefix(BucketReviewModeHistory, reviewModePrefix(current.Id)); err != nil {
				return err
			}
		}
		if err := b.Delete(BucketReviewResponsibilities, current.Id); err != nil {
			return err
		}
		if err := b.Put(BucketReviewResponsibilitiesRetired, current.Id, raw); err != nil {
			return err
		}
		if counted {
			if err := b.Put(BucketReviewRetiredCounts, reviewRetiredCountKey(current.Owner), count); err != nil {
				return err
			}
		}
		return b.DeletePrefix(BucketReviewDecisions, reviewDecisionPrefix(current.Id))
	})
}

func checkReviewResponsibilityOwner(current, rec *lobslawv1.ReviewResponsibility, expected uint64) error {
	if current.Revision != expected {
		return fmt.Errorf("%w: review responsibility %s stale read, expected revision %d current %d", ErrClaimConflict, rec.Id, expected, current.Revision)
	}
	if current.Owner != rec.Owner || current.BotId != rec.BotId {
		return fmt.Errorf("%w: review responsibility %s belongs to another owner or bot", ErrClaimConflict, rec.Id)
	}
	return nil
}

func (f *FSM) checkReviewResponsibilityCas(current, rec *lobslawv1.ReviewResponsibility, expected uint64) error {
	if current != nil {
		return checkReviewResponsibilityOwner(current, rec, expected)
	}
	if expected != 0 {
		return fmt.Errorf("%w: review responsibility %s missing, expected revision %d", ErrClaimConflict, rec.Id, expected)
	}
	return f.checkReviewResponsibilityCapacity(rec.Owner)
}

func (f *FSM) checkReviewResponsibilityCapacity(owner string) error {
	total, owned := 0, 0
	if err := f.store.ForEach(BucketReviewResponsibilities, func(_ string, raw []byte) error {
		var r lobslawv1.ReviewResponsibility
		if err := proto.Unmarshal(raw, &r); err != nil {
			return err
		}
		total++
		if r.Owner == owner {
			owned++
		}
		return nil
	}); err != nil {
		return err
	}
	if total >= MaxReviewResponsibilities || owned >= MaxReviewResponsibilitiesPerOwner {
		return reviewInvalid("review responsibility limit reached")
	}
	counted, err := f.reviewRetirementActive()
	if err != nil || !counted {
		return err
	}
	retired, err := f.retiredCount(owner)
	if err != nil {
		return err
	}
	if retired >= MaxReviewRetiredPerOwner {
		return reviewInvalid("review responsibility retirement limit reached")
	}
	return nil
}
