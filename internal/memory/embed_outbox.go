package memory

import (
	"context"
	"errors"
	"fmt"
	"time"

	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

const embedOutboxBackfillKey = "embed-outbox-backfill-v1"

// updateEmbedOutbox runs inside the transaction that writes the source or its vector.
func (s *Store) updateEmbedOutbox(tx *bolt.Tx, bucket, key string, raw []byte) error {
	if bucket != BucketEpisodicRecords && bucket != BucketVectorRecords {
		return nil
	}
	state, err := readContract(tx)
	if err != nil {
		return err
	}
	if state.Active < 3 {
		return nil
	}
	switch bucket {
	case BucketEpisodicRecords:
		// Only a new record is queued; rewriting one that already has a vector must not index it twice.
		if tx.Bucket([]byte(BucketEpisodicRecords)).Get([]byte(key)) != nil {
			return nil
		}
		return s.putEmbedOutbox(tx, &lobslawv1.EmbedOutboxRecord{RecordId: key})
	case BucketVectorRecords:
		var v lobslawv1.VectorRecord
		if err := proto.Unmarshal(raw, &v); err != nil {
			return err
		}
		if len(v.Embedding) > 0 {
			for _, source := range v.SourceIds {
				if err := tx.Bucket([]byte(BucketEmbedOutbox)).Delete([]byte(source)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func deleteMemoryValue(tx *bolt.Tx, bucket, key string) error {
	if bucket == BucketEpisodicRecords {
		if outbox := tx.Bucket([]byte(BucketEmbedOutbox)); outbox != nil {
			if err := outbox.Delete([]byte(key)); err != nil {
				return err
			}
		}
	}
	return tx.Bucket([]byte(bucket)).Delete([]byte(key))
}

func (s *Store) putEmbedOutbox(tx *bolt.Tx, entry *lobslawv1.EmbedOutboxRecord) error {
	raw, err := proto.Marshal(entry)
	if err != nil {
		return err
	}
	sealed, err := s.cipher.Seal(raw)
	if err != nil {
		return err
	}
	bucket := tx.Bucket([]byte(BucketEmbedOutbox))
	if bucket == nil {
		return errors.New("embedding outbox bucket missing")
	}
	return bucket.Put([]byte(entry.RecordId), sealed)
}

func (f *FSM) applyEmbedOutbox(update *lobslawv1.EmbedOutboxUpdate) error {
	if update == nil {
		return errors.New("embedding outbox: missing update")
	}
	return f.store.loadDB().Update(func(tx *bolt.Tx) error {
		if update.Backfill {
			return f.store.backfillEmbedOutbox(tx)
		}
		entry := update.Entry
		if entry == nil || entry.RecordId == "" {
			return errors.New("embedding outbox: missing source ID")
		}
		source := tx.Bucket([]byte(BucketEpisodicRecords)).Get([]byte(entry.RecordId))
		if source == nil {
			return nil
		}
		outbox := tx.Bucket([]byte(BucketEmbedOutbox))
		previous := outbox.Get([]byte(entry.RecordId))
		if len(update.ExpectedRecord) == 0 {
			return errors.New("embedding outbox: missing source fingerprint")
		}
		raw, err := f.store.cipher.OpenTo(nil, source)
		if err != nil {
			return err
		}
		if previous == nil {
			return nil
		}
		// Compared as messages, not bytes, so replicas whose encoders differ still agree.
		var stored, expected lobslawv1.EpisodicRecord
		if proto.Unmarshal(raw, &stored) != nil || proto.Unmarshal(update.ExpectedRecord, &expected) != nil || !proto.Equal(&stored, &expected) {
			return nil
		}
		raw, err = f.store.cipher.OpenTo(nil, previous)
		if err != nil {
			return err
		}
		var saved lobslawv1.EmbedOutboxRecord
		if err := proto.Unmarshal(raw, &saved); err != nil {
			return err
		}
		if saved.Failed {
			return nil
		}
		if update.Vector == nil {
			if entry.Attempts != saved.Attempts+1 || entry.Failed != (entry.Attempts >= embedOutboxMaxAttempts) {
				return errors.New("embedding outbox: invalid attempt")
			}
			return f.store.putEmbedOutbox(tx, entry)
		}
		if entry.Attempts != saved.Attempts {
			return nil
		}
		v := update.Vector
		if v.Id == "" || len(v.Embedding) == 0 || len(v.SourceIds) != 1 || v.SourceIds[0] != entry.RecordId {
			return errors.New("embedding outbox: invalid vector")
		}
		v.Norm = norm(v.Embedding)
		raw, err = proto.Marshal(v)
		if err != nil {
			return err
		}
		return putArchiveValue(tx, f.store, BucketVectorRecords, v.Id, raw)
	})
}

func (s *Store) backfillEmbedOutbox(tx *bolt.Tx) error {
	meta := tx.Bucket([]byte(BucketRaftMeta))
	if meta.Get([]byte(embedOutboxBackfillKey)) != nil {
		return nil
	}
	indexed := make(map[string]bool)
	if err := tx.Bucket([]byte(BucketVectorRecords)).ForEach(func(_, sealed []byte) error {
		raw, err := s.cipher.OpenTo(nil, sealed)
		if err != nil {
			return err
		}
		var v lobslawv1.VectorRecord
		if err := proto.Unmarshal(raw, &v); err != nil {
			return err
		}
		if len(v.Embedding) > 0 {
			for _, id := range v.SourceIds {
				indexed[id] = true
			}
		}
		return nil
	}); err != nil {
		return err
	}
	outbox := tx.Bucket([]byte(BucketEmbedOutbox))
	if err := tx.Bucket([]byte(BucketEpisodicRecords)).ForEach(func(id, _ []byte) error {
		if indexed[string(id)] || outbox.Get(id) != nil {
			return nil
		}
		return s.putEmbedOutbox(tx, &lobslawv1.EmbedOutboxRecord{RecordId: string(id)})
	}); err != nil {
		return err
	}
	return putArchiveValue(tx, s, BucketRaftMeta, embedOutboxBackfillKey, []byte{1})
}

// EmbedOutboxStats counts all outstanding entries, including permanently failed ones.
func (s *Store) EmbedOutboxStats() (depth, failed int, err error) {
	state, err := s.ContractState()
	if err != nil || state.Active < 3 {
		return 0, 0, err
	}
	err = s.ForEach(BucketEmbedOutbox, func(_ string, raw []byte) error {
		var entry lobslawv1.EmbedOutboxRecord
		if err := proto.Unmarshal(raw, &entry); err != nil {
			return err
		}
		depth++
		if entry.Failed {
			failed++
		}
		return nil
	})
	return depth, failed, err
}

func (d *DreamRunner) applyEmbedUpdate(update *lobslawv1.EmbedOutboxUpdate) error {
	return d.applyEntry(&lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_PUT, Payload: &lobslawv1.LogEntry_EmbedOutboxUpdate{EmbedOutboxUpdate: update}})
}

func (d *DreamRunner) backfillEmbeddings(ctx context.Context) error {
	state, err := d.store.ContractState()
	if err != nil {
		return err
	}
	if state.Active < 3 {
		return nil
	}
	if _, err := d.store.Get(BucketRaftMeta, embedOutboxBackfillKey); err == nil {
		return nil
	} else if !IsNotFound(err) {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return d.applyEmbedUpdate(&lobslawv1.EmbedOutboxUpdate{Backfill: true})
}

func (d *DreamRunner) drainEmbeddings(ctx context.Context, now time.Time) error {
	state, err := d.store.ContractState()
	if err != nil {
		return err
	}
	if state.Active < 3 {
		return nil
	}
	if !d.embedDraining.CompareAndSwap(false, true) {
		return nil
	}
	defer d.embedDraining.Store(false)
	if d.embedder == nil || now.Before(d.embedRetryAfter) {
		return nil
	}
	var pending []*lobslawv1.EmbedOutboxRecord
	if err := d.store.ForEach(BucketEmbedOutbox, func(_ string, raw []byte) error {
		var entry lobslawv1.EmbedOutboxRecord
		if err := proto.Unmarshal(raw, &entry); err != nil {
			return err
		}
		if !entry.Failed && (entry.RetryAfter == nil || !now.Before(entry.RetryAfter.AsTime())) && len(pending) < embedOutboxDrainLimit {
			pending = append(pending, &entry)
		}
		return nil
	}); err != nil {
		return err
	}
	for _, entry := range pending {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw, err := d.store.Get(BucketEpisodicRecords, entry.RecordId)
		if IsNotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		var rec lobslawv1.EpisodicRecord
		if err := proto.Unmarshal(raw, &rec); err != nil {
			return err
		}
		v, embedErr := embeddingVector(ctx, d.embedder, &rec)
		if err := ctx.Err(); err != nil {
			return err
		}
		update := &lobslawv1.EmbedOutboxUpdate{Entry: entry, ExpectedRecord: raw, Vector: v}
		if embedErr != nil {
			entry.Attempts++
			entry.Failed = entry.Attempts >= embedOutboxMaxAttempts
			d.embedFailures++
			backoff := embedOutboxBackoff
			for i := uint32(1); i < d.embedFailures && backoff < embedOutboxMaxBackoff; i++ {
				backoff = min(backoff*2, embedOutboxMaxBackoff)
			}
			d.embedRetryAfter = now.Add(backoff)
			entry.RetryAfter = timestamppb.New(d.embedRetryAfter)
			d.logger.Warn("dream: embedding deferred", "record_id", entry.RecordId, "attempts", entry.Attempts, "failed", entry.Failed, "err", embedErr)
		}
		if err := d.applyEmbedUpdate(update); err != nil {
			return fmt.Errorf("embedding outbox: apply: %w", err)
		}
		if embedErr != nil {
			break
		}
		d.embedFailures = 0
		d.embedRetryAfter = time.Time{}
	}
	return nil
}
