package memory

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"slices"

	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/pkg/crypto"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// reviewRetiredCountSize is the width of a stored retirement count, a big-endian uint64.
const reviewRetiredCountSize = 8

// reviewRetiredCountKey is the owner's fixed-width bucket key.
func reviewRetiredCountKey(owner string) string {
	sum := sha256.Sum256([]byte(owner))
	return hex.EncodeToString(sum[:])
}

func validReviewRetiredCountKey(key []byte) bool {
	return len(key) == 2*sha256.Size && !slices.ContainsFunc(key, func(c byte) bool {
		return (c < '0' || c > '9') && (c < 'a' || c > 'f')
	})
}

// activateReviewRetirement creates the counts bucket and counts each owner's retired IDs from the retired bucket.
func activateReviewRetirement(tx *bolt.Tx, cipher *crypto.Cipher) error {
	counts, err := tx.CreateBucketIfNotExists([]byte(BucketReviewRetiredCounts))
	if err != nil {
		return err
	}
	owners := map[string]uint64{}
	var buf []byte
	err = tx.Bucket([]byte(BucketReviewResponsibilitiesRetired)).ForEach(func(k, v []byte) error {
		plain, err := cipher.OpenTo(buf, v)
		if err != nil {
			return fmt.Errorf("backfill %s/%s: %w", BucketReviewResponsibilitiesRetired, k, err)
		}
		buf = plain
		var rec lobslawv1.ReviewResponsibility
		if err := proto.Unmarshal(plain, &rec); err != nil {
			return fmt.Errorf("backfill %s/%s: %w", BucketReviewResponsibilitiesRetired, k, err)
		}
		owners[rec.Owner]++
		return nil
	})
	if err != nil {
		return err
	}
	for owner, n := range owners {
		sealed, err := cipher.Seal(binary.BigEndian.AppendUint64(nil, n))
		if err != nil {
			return err
		}
		if err := counts.Put([]byte(reviewRetiredCountKey(owner)), sealed); err != nil {
			return err
		}
	}
	return nil
}

// reviewRetirementActive reads the replicated contract, so every replica gates the bound at the same log index.
func (f *FSM) reviewRetirementActive() (bool, error) {
	state, err := f.store.ContractState()
	if err != nil {
		return false, err
	}
	return state.Active >= contractReviewRetirement, nil
}

// retiredCount is a point lookup, so create stays flat however many IDs an owner has retired.
func (f *FSM) retiredCount(owner string) (uint64, error) {
	return retiredCountOf(f.store, owner)
}

func retiredCountOf(s *Store, owner string) (uint64, error) {
	raw, err := s.Get(BucketReviewRetiredCounts, reviewRetiredCountKey(owner))
	if IsNotFound(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if len(raw) != reviewRetiredCountSize {
		return 0, fmt.Errorf("%w: review retired count is %d bytes", ErrStorage, len(raw))
	}
	return binary.BigEndian.Uint64(raw), nil
}

// RetiredResponsibilities is how many responsibility IDs the owner has retired since contract 12 counted them.
func (s *ReviewStateStore) RetiredResponsibilities(_ context.Context, owner string) (uint64, error) {
	state, err := s.store.ContractState()
	if err != nil {
		return 0, err
	}
	if state.Active < contractReviewRetirement {
		return 0, nil
	}
	return retiredCountOf(s.store, owner)
}
