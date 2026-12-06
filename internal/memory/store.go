package memory

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	bolt "go.etcd.io/bbolt"

	"github.com/jmylchreest/lobslaw/pkg/crypto"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// Store wraps the application-state bbolt file (state.db) with
// at-rest encryption via nacl/secretbox. Values are encrypted before
// they hit disk; callers see plaintext.
//
// The underlying *bolt.DB is held behind atomic.Pointer so snapshot restore
// can publish a prepared replacement without invalidating outside Store references.
// A lifecycle mutex serializes restore and close; the canonical path is separate
// because bbolt retains the staging filename after the replacement is renamed.
type Store struct {
	lifecycle sync.Mutex
	path      string
	closed    bool
	readOnly  bool
	failed    chan struct{}
	failure   atomic.Pointer[restoreFailure]

	db     atomic.Pointer[bolt.DB]
	key    crypto.Key
	cipher *crypto.Cipher
}

// OpenStore opens (and creates if missing) the state.db file at path.
// Every configured bucket is ensured on open. The key is used to
// encrypt/decrypt every value.
func OpenStore(path string, key crypto.Key) (*Store, error) {
	return openStore(path, key, false, nil)
}

// OpenStoreReadOnly opens an existing image for offline recovery inspection.
// It bypasses recovery markers but cannot mutate buckets or restore snapshots.
// Stop the node and retain all recovery files before inspecting either image.
func OpenStoreReadOnly(path string, key crypto.Key) (*Store, error) {
	return openStore(path, key, true, nil)
}

func openStore(path string, key crypto.Key, readOnly bool, preflight func(*Store) error) (*Store, error) {
	if !readOnly {
		if err := checkRestoreRecovery(path); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("create state.db parent dir: %w", err)
		}
	}
	db, err := bolt.Open(path, 0o600, &bolt.Options{ReadOnly: readOnly, Timeout: storeOpenTimeout})
	if err != nil {
		return nil, fmt.Errorf("open state.db %q: %w", path, err)
	}

	c, err := crypto.NewCipher(key)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("prepare cipher: %w", err)
	}
	s := &Store{key: key, cipher: c, path: path, readOnly: readOnly, failed: make(chan struct{})}
	s.db.Store(db)
	if preflight != nil {
		if err := preflight(s); err != nil {
			_ = s.Close()
			return nil, err
		}
	}
	if err := s.prepareFormat(); err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("prepare state format: %w", err)
	}

	if !readOnly {
		if err := s.loadDB().Update(func(tx *bolt.Tx) error {
			state, err := readContract(tx)
			if err != nil {
				return err
			}
			for _, name := range allBuckets {
				if (state.Active < 2 && isTeamBucket(name)) || (state.Active < 3 && name == BucketEmbedOutbox) {
					continue
				}
				if _, err := tx.CreateBucketIfNotExists([]byte(name)); err != nil {
					return fmt.Errorf("create bucket %q: %w", name, err)
				}
			}
			return nil
		}); err != nil {
			_ = s.Close()
			return nil, err
		}
	}
	if !readOnly {
		if err := s.loadDB().Update(s.rebuildDerived); err != nil {
			_ = s.Close()
			return nil, fmt.Errorf("rebuild derived records: %w", err)
		}
	}

	return s, nil
}

// loadDB returns the live *bolt.DB. Per atomic.Pointer semantics,
// the value never changes mid-call — long-running transactions
// (View, Update) hold their own reference for the txn duration.
func (s *Store) loadDB() *bolt.DB {
	return s.db.Load()
}

// Close closes the underlying bbolt database.
func (s *Store) Close() error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	db := s.loadDB()
	if db == nil {
		return nil
	}
	return db.Close()
}

// Put encrypts value and writes it at bucket/key.
func (s *Store) Put(bucket, key string, value []byte) error {
	return s.Batch(func(batch *StoreBatch) error { return batch.Put(bucket, key, value) })
}

// StoreBatch is valid only within its Store.Batch callback; use it for all writes in that callback.
type StoreBatch struct {
	store *Store
	tx    *bolt.Tx
}

// Batch commits the callback's writes in one transaction, rolling them all back on error.
func (s *Store) Batch(fn func(*StoreBatch) error) error {
	return s.update(func(tx *bolt.Tx) error {
		return fn(&StoreBatch{store: s, tx: tx})
	})
}

// ErrStorage marks a read or write the local store could not complete, as opposed to one the apply logic refused.
var ErrStorage = errors.New("memory store failed")

// openStored decrypts a stored value into dst; a failure is local to this node, so it is ErrStorage.
func (s *Store) openStored(dst, sealed []byte) ([]byte, error) {
	plaintext, err := s.cipher.OpenTo(dst, sealed)
	if err != nil {
		return nil, fmt.Errorf("%w: decrypt: %w", ErrStorage, err)
	}
	return plaintext, nil
}

// update runs fn in one write transaction; see storageTx.
func (s *Store) update(fn func(*bolt.Tx) error) error { return storageTx(s.loadDB().Update, fn) }

// view runs fn in one read transaction; see storageTx.
func (s *Store) view(fn func(*bolt.Tx) error) error { return storageTx(s.loadDB().View, fn) }

// storageTx returns fn's own error unchanged and wraps any other failure (open, commit, sync) in ErrStorage.
func storageTx(run func(func(*bolt.Tx) error) error, fn func(*bolt.Tx) error) error {
	var fnErr error
	err := run(func(tx *bolt.Tx) error {
		fnErr = fn(tx)
		return fnErr
	})
	if err != nil && fnErr == nil {
		return fmt.Errorf("%w: %w", ErrStorage, err)
	}
	return err
}

// Put seals value with the store cipher and writes it within the batch transaction.
func (b *StoreBatch) Put(bucket, key string, value []byte) error {
	sealed, err := b.store.cipher.Seal(value)
	if err != nil {
		return fmt.Errorf("seal %s/%s: %w", bucket, key, err)
	}
	if bucket == BucketBotInbox {
		if err := b.store.updateInboxActivity(b.tx, key, value); err != nil {
			return err
		}
	}
	if bucket == BucketTaskApprovals {
		if err := b.store.updateTaskHistory(b.tx, key, value); err != nil {
			return err
		}
	}
	if err := b.store.updateChatSchedule(b.tx, bucket, key, value); err != nil {
		return err
	}
	bkt := b.tx.Bucket([]byte(bucket))
	if bkt == nil {
		return fmt.Errorf("bucket %q not found", bucket)
	}
	return bkt.Put([]byte(key), sealed)
}

// Get reads and decrypts bucket/key. Returns types.ErrNotFound on miss.
func (s *Store) Get(bucket, key string) ([]byte, error) {
	var sealed []byte
	err := s.view(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(bucket))
		if b == nil {
			return fmt.Errorf("bucket %q not found", bucket)
		}
		raw := b.Get([]byte(key))
		if raw == nil {
			return types.ErrNotFound
		}
		// Copy — bbolt forbids using the slice outside the transaction.
		sealed = append(sealed[:0], raw...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	plaintext, err := s.openStored(nil, sealed)
	if err != nil {
		return nil, fmt.Errorf("%s/%s: %w", bucket, key, err)
	}
	return plaintext, nil
}

// Delete is idempotent — no error on missing key. Required by log
// replay semantics: re-applying a delete entry must not fail.
func (s *Store) Delete(bucket, key string) error {
	return s.Batch(func(batch *StoreBatch) error { return batch.Delete(bucket, key) })
}

// Delete removes a key within the batch transaction and succeeds if the key is absent.
func (b *StoreBatch) Delete(bucket, key string) error {
	if bucket == BucketBotInbox {
		if err := b.store.updateInboxActivity(b.tx, key, nil); err != nil {
			return err
		}
	}
	if bucket == BucketTaskApprovals {
		if err := b.store.updateTaskHistory(b.tx, key, nil); err != nil {
			return err
		}
	}
	if err := b.store.updateChatSchedule(b.tx, bucket, key, nil); err != nil {
		return err
	}
	if b.tx.Bucket([]byte(bucket)) == nil {
		return fmt.Errorf("bucket %q not found", bucket)
	}
	return deleteMemoryValue(b.tx, bucket, key)
}

// DeletePrefix removes matching keys without opening values or updating derived indexes.
func (b *StoreBatch) DeletePrefix(bucket, prefix string) error {
	bkt := b.tx.Bucket([]byte(bucket))
	if bkt == nil {
		return fmt.Errorf("bucket %q not found", bucket)
	}
	p := []byte(prefix)
	c := bkt.Cursor()
	// Re-seek after deletion because cursor positions can move as nodes change.
	for k, _ := c.Seek(p); k != nil && bytes.HasPrefix(k, p); k, _ = c.Seek(p) {
		if err := c.Delete(); err != nil {
			return fmt.Errorf("delete %s/%s: %w", bucket, k, err)
		}
	}
	return nil
}

// ForEach walks every key/value pair in bucket, calling fn with the
// decrypted plaintext. fn may not retain the value beyond its return
// (the slice is valid only within the enclosing transaction).
func (s *Store) ForEach(bucket string, fn func(key string, value []byte) error) error {
	return s.view(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(bucket))
		if b == nil {
			return fmt.Errorf("bucket %q not found", bucket)
		}
		// One buffer for the whole walk. The retention rule above is
		// what makes this safe: every plaintext is handed out, used,
		// and overwritten by the next record.
		var buf []byte
		return b.ForEach(func(k, v []byte) error {
			plaintext, err := s.openStored(buf, v)
			if err != nil {
				return fmt.Errorf("%s/%s: %w", bucket, string(k), err)
			}
			buf = plaintext
			return fn(string(k), plaintext)
		})
	})
}

// ForEachDecryptable walks a bucket, SKIPPING records it cannot
// decrypt, and returns how many it skipped.
//
// ForEach aborts on the first decrypt failure, which is right for a
// read path — a caller asking for records should not silently receive
// a subset. It is wrong for the two callers here:
//
//   - the embedding-model guard, which wants one stamp and should not
//     stop a node booting because some other record is unreadable
//   - backfill, a MIGRATION tool, where one record written under a
//     rotated key would otherwise block re-embedding the whole corpus
//
// A store can hold records from more than one key generation, and
// neither of those callers is the one that should discover it fatally.
// The count is returned rather than logged so the caller can decide:
// all records skipped means the key is simply wrong, which is a very
// different situation from a few old ones.
func (s *Store) ForEachDecryptable(bucket string, fn func(key string, value []byte) error) (skipped int, err error) {
	err = s.loadDB().View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(bucket))
		if b == nil {
			return fmt.Errorf("bucket %q not found", bucket)
		}
		var buf []byte
		return b.ForEach(func(k, v []byte) error {
			plaintext, derr := s.cipher.OpenTo(buf, v)
			if derr != nil {
				skipped++
				return nil
			}
			buf = plaintext
			return fn(string(k), plaintext)
		})
	})
	return skipped, err
}

// ForEachPrefix walks the key/value pairs in bucket whose key starts
// with prefix, in ascending key order, calling fn with the decrypted
// plaintext. Same retention rule as ForEach: fn may not hold the
// value past its return.
//
// Exists because session transcripts are keyed "<session>:<seq>" in a
// bucket shared by every session — a full ForEach would decrypt every
// message in the cluster to read one conversation. The bbolt cursor
// seeks straight to the range.
//
// An empty prefix is equivalent to ForEach.
func (s *Store) ForEachPrefix(bucket, prefix string, fn func(key string, value []byte) error) error {
	return s.view(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(bucket))
		if b == nil {
			return fmt.Errorf("bucket %q not found", bucket)
		}
		p := []byte(prefix)
		c := b.Cursor()
		var buf []byte
		for k, v := c.Seek(p); k != nil && bytes.HasPrefix(k, p); k, v = c.Next() {
			plaintext, err := s.openStored(buf, v)
			if err != nil {
				return fmt.Errorf("%s/%s: %w", bucket, string(k), err)
			}
			buf = plaintext
			if err := fn(string(k), plaintext); err != nil {
				return err
			}
		}
		return nil
	})
}

// ForEachRange is ForEachPrefix for the keys from first to last inclusive, in key order.
func (s *Store) ForEachRange(bucket, first, last string, fn func(key string, value []byte) error) error {
	return s.view(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(bucket))
		if b == nil {
			return fmt.Errorf("bucket %q not found", bucket)
		}
		end := []byte(last)
		c := b.Cursor()
		var buf []byte
		for k, v := c.Seek([]byte(first)); k != nil && bytes.Compare(k, end) <= 0; k, v = c.Next() {
			plaintext, err := s.openStored(buf, v)
			if err != nil {
				return fmt.Errorf("%s/%s: %w", bucket, string(k), err)
			}
			buf = plaintext
			if err := fn(string(k), plaintext); err != nil {
				return err
			}
		}
		return nil
	})
}

// WriteSnapshot dumps the entire state.db to w via bbolt's
// Tx.WriteTo. The dump is a self-consistent snapshot at the
// transaction boundary.
//
// Callers use this from raft.FSMSnapshot.Persist.
func (s *Store) WriteSnapshot(w io.Writer) error {
	return s.loadDB().View(func(tx *bolt.Tx) error {
		_, err := tx.WriteTo(w)
		return err
	})
}
