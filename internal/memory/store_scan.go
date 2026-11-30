package memory

import (
	"bytes"
	"fmt"

	bolt "go.etcd.io/bbolt"
)

// ForEachBytes is ForEach with the key as bbolt's own bytes, so a scan
// that keeps a few records pays for a key copy only on those. fn may
// retain neither key nor value past its return.
func (s *Store) ForEachBytes(bucket string, fn func(key, value []byte) error) error {
	return s.loadDB().View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(bucket))
		if b == nil {
			return fmt.Errorf("bucket %q not found", bucket)
		}
		var buf []byte
		return b.ForEach(func(k, v []byte) error {
			plaintext, err := s.cipher.OpenTo(buf, v)
			if err != nil {
				return fmt.Errorf("decrypt %s/%s: %w", bucket, k, err)
			}
			buf = plaintext
			return fn(k, plaintext)
		})
	})
}

// ForEachPrefixBytes is ForEachPrefix with ForEachBytes' key and retention rule.
func (s *Store) ForEachPrefixBytes(bucket, prefix string, fn func(key, value []byte) error) error {
	return s.loadDB().View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(bucket))
		if b == nil {
			return fmt.Errorf("bucket %q not found", bucket)
		}
		p := []byte(prefix)
		c := b.Cursor()
		var buf []byte
		for k, v := c.Seek(p); k != nil && bytes.HasPrefix(k, p); k, v = c.Next() {
			plaintext, err := s.cipher.OpenTo(buf, v)
			if err != nil {
				return fmt.Errorf("decrypt %s/%s: %w", bucket, k, err)
			}
			buf = plaintext
			if err := fn(k, plaintext); err != nil {
				return err
			}
		}
		return nil
	})
}
