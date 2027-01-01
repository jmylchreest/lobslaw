package memory

import (
	"testing"

	bolt "go.etcd.io/bbolt"
)

func TestDevRetiredWaitingBucketIsDroppedOnOpen(t *testing.T) {
	s := taskStore(t)
	if err := s.store.loadDB().Update(func(tx *bolt.Tx) error {
		_, err := tx.CreateBucket([]byte(devRetiredWaitingBucket))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(s.store.path, s.store.key)
	if err != nil {
		t.Fatalf("data from next-8 must open: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	if err := reopened.loadDB().View(func(tx *bolt.Tx) error {
		if tx.Bucket([]byte(devRetiredWaitingBucket)) != nil {
			t.Error("old waiting bucket kept")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
