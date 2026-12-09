package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	bolt "go.etcd.io/bbolt"

	"github.com/jmylchreest/lobslaw/internal/dataformat"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
)

const formatBucket = "data_format"
const formatKey = "manifest"

type StateFormat struct {
	Version  int    `json:"version"`
	Protocol string `json:"protocol"`
}

func readStateFormat(tx *bolt.Tx) (StateFormat, error) {
	var format StateFormat
	if b := tx.Bucket([]byte(formatBucket)); b != nil {
		raw := b.Get([]byte(formatKey))
		if raw == nil {
			return format, errors.New("missing state format manifest")
		}
		if err := json.Unmarshal(raw, &format); err != nil {
			return format, err
		}
		if format.Version < 1 {
			return format, errors.New("invalid state format version")
		}
	}
	return format, nil
}

func validateStateFormat(tx *bolt.Tx, cipher *crypto.Cipher, validateRecords bool) (StateFormat, error) {
	state, err := readContract(tx)
	if err != nil {
		return StateFormat{}, err
	}
	format, err := readStateFormat(tx)
	if err != nil {
		return format, err
	}
	if format.Version > 0 && state.Active != uint32(format.Version) {
		return format, errors.New("active contract and state schema disagree")
	}
	if format.Version > dataformat.StateVersion {
		return format, fmt.Errorf("state format %d is newer than supported %d", format.Version, dataformat.StateVersion)
	}
	compatible := (format.Version == 0 && format.Protocol == "") || dataformat.CompatibleState(format.Version, format.Protocol)
	if !compatible {
		return format, fmt.Errorf("state requires protocol %q; binary supports %q", format.Protocol, dataformat.ClusterProtocol)
	}
	err = tx.ForEach(func(name []byte, b *bolt.Bucket) error {
		if string(name) == formatBucket {
			return nil
		}
		if state.Active < 3 && string(name) == BucketEmbedOutbox {
			return errors.New("contract below 3 contains embedding outbox")
		}
		if state.Active < 3 && string(name) == BucketRaftMeta && b.Get([]byte(embedOutboxBackfillKey)) != nil {
			return errors.New("contract below 3 contains embedding backfill marker")
		}
		if state.Active < 2 && isTeamBucket(string(name)) {
			return errors.New("contract 1 contains team-only buckets")
		}
		if state.Active < contractProfileMemory && string(name) == bucketProfileReviews {
			return errors.New("contract below 11 contains profile reviews")
		}
		if !slices.Contains(allBuckets, string(name)) {
			return fmt.Errorf("unsupported state bucket %q; use a binary supporting the source features", name)
		}
		return b.ForEach(func(k, v []byte) error {
			if v == nil && b.Bucket(k) != nil {
				return fmt.Errorf("unexpected nested bucket in %q", name)
			}
			// Notification key index is derived plaintext, rebuilt on open/restore.
			if string(name) == bucketInboxNotificationKeys || string(name) == bucketTaskHistory {
				return nil
			}
			if validateRecords || format.Version == 0 {
				if _, err := cipher.OpenTo(nil, v); err != nil {
					return fmt.Errorf("validate encrypted state bucket %q: %w", name, err)
				}
			}
			return nil
		})
	})
	return format, err
}

// upgradeStateDB runs only on a private candidate or an empty database. The
// initial migration adds format metadata; payloads and their encryption stay
// byte-for-byte unchanged. Later migrations must join this ordered registry.
func upgradeStateDB(db *bolt.DB, cipher *crypto.Cipher) error {
	return db.Update(func(tx *bolt.Tx) error {
		format, err := validateStateFormat(tx, cipher, true)
		if err != nil {
			return err
		}
		steps := []dataformat.Step[*bolt.Tx]{
			{From: 0, To: 1, Name: "record-state-format", Apply: func(_ context.Context, tx *bolt.Tx) (*bolt.Tx, error) {
				return tx, writeStateFormat(tx, StateFormat{Version: 1, Protocol: dataformat.PreviousStateProtocol})
			}},
			{From: 1, To: 2, Name: "team-record-support", Apply: func(_ context.Context, tx *bolt.Tx) (*bolt.Tx, error) {
				return tx, activateContract(tx, 2)
			}},
			{From: 2, To: 3, Name: "embedding-outbox-support", Apply: func(_ context.Context, tx *bolt.Tx) (*bolt.Tx, error) {
				return tx, activateContract(tx, 3)
			}},
			{From: 3, To: 4, Name: "watch-state-support", Apply: func(_ context.Context, tx *bolt.Tx) (*bolt.Tx, error) {
				return tx, activateContract(tx, 4)
			}},
			{From: 4, To: 5, Name: "bot-capacity-support", Apply: func(_ context.Context, tx *bolt.Tx) (*bolt.Tx, error) {
				return tx, activateContract(tx, 5)
			}},
			{From: 5, To: 6, Name: "work-audience-support", Apply: func(_ context.Context, tx *bolt.Tx) (*bolt.Tx, error) {
				return tx, activateContract(tx, 6)
			}},
			{From: 6, To: 7, Name: "connector-provenance-support", Apply: func(_ context.Context, tx *bolt.Tx) (*bolt.Tx, error) {
				return tx, activateContract(tx, 7)
			}},
			{From: 7, To: 8, Name: "untrusted-exposure-support", Apply: func(_ context.Context, tx *bolt.Tx) (*bolt.Tx, error) {
				return tx, activateContract(tx, 8)
			}},
			{From: 8, To: 9, Name: "exposed-actions-support", Apply: func(_ context.Context, tx *bolt.Tx) (*bolt.Tx, error) {
				return tx, activateContract(tx, 9)
			}},
			{From: 9, To: 10, Name: "work-restrictions-support", Apply: func(_ context.Context, tx *bolt.Tx) (*bolt.Tx, error) {
				return tx, activateContract(tx, 10)
			}},
			{From: 10, To: 11, Name: "profile-memory-support", Apply: func(_ context.Context, tx *bolt.Tx) (*bolt.Tx, error) {
				return tx, activateContract(tx, 11)
			}},
		}

		target := max(1, format.Version)
		if format.Version == 0 {
			for _, name := range teamBuckets {
				if tx.Bucket([]byte(name)) != nil {
					target = 2
					break
				}
			}
		}
		if format.Version == 0 && tx.Bucket([]byte(BucketEmbedOutbox)) != nil {
			target = 3
		}
		_, err = dataformat.Upgrade(context.Background(), tx, format.Version, target, steps)
		return err
	})
}

func writeStateFormat(tx *bolt.Tx, format StateFormat) error {
	b, err := tx.CreateBucketIfNotExists([]byte(formatBucket))
	if err != nil {
		return err
	}
	raw, err := json.Marshal(format)
	if err != nil {
		return err
	}
	return b.Put([]byte(formatKey), raw)
}

func (s *Store) prepareFormat() error {
	db := s.loadDB()
	var format StateFormat
	var populated bool
	if err := db.View(func(tx *bolt.Tx) error {
		var err error
		format, err = validateStateFormat(tx, s.cipher, false)
		if err != nil {
			return err
		}
		return tx.ForEach(func(_ []byte, b *bolt.Bucket) error {
			if k, _ := b.Cursor().First(); k != nil {
				populated = true
			}
			return nil
		})
	}); err != nil {
		return err
	}
	if s.readOnly || format.Version >= 1 {
		return nil
	}
	if !populated {
		return upgradeStateDB(db, s.cipher)
	}
	// Keep an immutable rollback image. An interrupted copy is never published.
	backup, err := os.CreateTemp(filepath.Dir(s.path), "state-before-migration-*.db")
	if err != nil {
		return err
	}
	path := backup.Name()
	copyErr := db.View(func(tx *bolt.Tx) error { _, err := tx.WriteTo(backup); return err })
	if err := errors.Join(copyErr, backup.Sync(), backup.Close()); err != nil {
		return fmt.Errorf("backup state before migration: %w", err)
	}
	if err := syncSnapshotDirectory(filepath.Dir(s.path)); err != nil {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	return s.RestoreFromSnapshot(file)
}
