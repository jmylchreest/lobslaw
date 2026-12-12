// Package questionjournal persists encrypted, single-use private chat
// checkpoints. It owns database transactions and the on-disk indexes.
package questionjournal

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
)

// Journal holds encrypted checkpoints for a single bot installation.
type Journal struct {
	path   string
	cipher *crypto.Cipher
}

const (
	receiptTTL = 24 * time.Hour
	maxActive  = 16
	maxBytes   = 512 << 10
)

func digest(a, b string) string {
	sum := sha256.Sum256([]byte(a + "\x00" + b))
	return hex.EncodeToString(sum[:])
}

var questionBucket = []byte("questions-v1")
var questionIndex = []byte("question-index-v1")

const maxQuestionRecords = 1024

// Only opaque digests appear in the index. An ordinary DM must not decrypt
// all the other users' checkpoints just to see whether this session is busy.
func sessionIndex(ref turn.SessionRef) []byte {
	return []byte(digest(ref.Channel+":"+ref.ChannelID, ref.UserID))
}

func sourceIndex(ref turn.SessionRef, turnID string) []byte {
	return []byte("source-" + digest(string(sessionIndex(ref)), turnID))
}

// Open prepares a journal scoped to the channel and bot token. Token rotation
// invalidates pending questions. No token or answer is written to the journal.
func Open(dir, channel, token string) (*Journal, error) {
	if dir == "" || channel == "" || token == "" {
		return nil, errors.New("missing question journal configuration")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	key := sha256.Sum256([]byte("hob/channel-questions/v1/" + channel + "/" + token))
	cipher, err := crypto.NewCipher(crypto.Key(key))
	if err != nil {
		return nil, err
	}
	s := &Journal{path: filepath.Join(dir, digest(channel, token)+".db"), cipher: cipher}
	return s, s.update(func(b *bolt.Bucket) error { _, err := s.prune(b); return err })
}

// Each transaction closes before any network or model call. bbolt also
// serialises a callback with a reconnecting handler on the same gateway.
func (s *Journal) update(f func(*bolt.Bucket) error) error {
	db, err := bolt.Open(s.path, 0600, &bolt.Options{Timeout: 2 * time.Second})
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	return db.Update(func(tx *bolt.Tx) error {
		if _, err := tx.CreateBucketIfNotExists(questionIndex); err != nil {
			return err
		}
		b, err := tx.CreateBucketIfNotExists(questionBucket)
		if err != nil {
			return err
		}
		return f(b)
	})
}

// Ordinary inbound messages only need a lookup. Avoid a write transaction
// (and a disk sync) for every message on a question-enabled channel.
func (s *Journal) view(f func(*bolt.Bucket) error) error {
	db, err := bolt.Open(s.path, 0600, &bolt.Options{ReadOnly: true, Timeout: 2 * time.Second})
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	return db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(questionBucket)
		if b == nil || tx.Bucket(questionIndex) == nil {
			return errors.New("question journal is missing")
		}
		return f(b)
	})
}

func (s *Journal) read(raw []byte) (*turn.QuestionCheckpoint, error) {
	if raw == nil {
		return nil, nil
	}
	data, err := s.cipher.OpenTo(nil, raw)
	if err != nil {
		return nil, err
	}
	var q turn.QuestionCheckpoint
	if err := json.Unmarshal(data, &q); err != nil {
		return nil, err
	}
	return &q, nil
}

func (s *Journal) put(b *bolt.Bucket, key []byte, q *turn.QuestionCheckpoint) error {
	data, err := json.Marshal(q)
	if err != nil {
		return err
	}
	sealed, err := s.cipher.Seal(data)
	if err != nil {
		return err
	}
	idx := b.Tx().Bucket(questionIndex)
	if q.Continuation != nil {
		if err := idx.Put(sessionIndex(q.Session), key); err != nil {
			return err
		}
		if err := idx.Put(sourceIndex(q.Session, q.TurnID), key); err != nil {
			return err
		}
	} else if err := idx.Delete(sessionIndex(q.Session)); err != nil {
		return err
	}
	return b.Put(key, sealed)
}

func closed(q *turn.QuestionCheckpoint) *turn.QuestionCheckpoint {
	return &turn.QuestionCheckpoint{ID: q.ID, Expires: q.Expires, Session: q.Session, TurnID: q.TurnID, Sender: q.Sender, Team: q.Team}
}

func (s *Journal) prune(b *bolt.Bucket) (int, error) {
	expired := make(map[string]*turn.QuestionCheckpoint)
	removed := make(map[string]*turn.QuestionCheckpoint)
	active := 0
	now := time.Now()
	err := b.ForEach(func(k, v []byte) error {
		q, err := s.read(v)
		if err != nil {
			return err
		}
		switch {
		case now.After(q.Expires.Add(receiptTTL)):
			removed[string(k)] = q
		case q.Continuation == nil:
		case !now.Before(q.Expires):
			expired[string(k)] = closed(q)
		default:
			active++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	idx := b.Tx().Bucket(questionIndex)
	for k, q := range removed {
		if q.Continuation != nil {
			if err := idx.Delete(sessionIndex(q.Session)); err != nil {
				return 0, err
			}
		}
		if err := idx.Delete(sourceIndex(q.Session, q.TurnID)); err != nil {
			return 0, err
		}
		if err := b.Delete([]byte(k)); err != nil {
			return 0, err
		}
	}
	for k, q := range expired {
		if err := s.put(b, []byte(k), q); err != nil {
			return 0, err
		}
	}
	return active, nil
}

// Save reserves one pending question per conversation and inbound turn.
func (s *Journal) Save(key string, q *turn.QuestionCheckpoint) error {
	if key == "" || q == nil || q.ID == "" || q.TurnID == "" || len(q.Continuation) == 0 {
		return errors.New("incomplete question checkpoint")
	}
	if len(q.Continuation) > maxBytes {
		return errors.New("question exceeds checkpoint limit")
	}
	return s.update(func(b *bolt.Bucket) error {
		active, err := s.prune(b)
		if err != nil {
			return err
		}
		idx := b.Tx().Bucket(questionIndex)
		if idx.Get(sessionIndex(q.Session)) != nil || idx.Get(sourceIndex(q.Session, q.TurnID)) != nil {
			return errors.New("question already registered")
		}
		if active >= maxActive || b.Stats().KeyN >= maxQuestionRecords || b.Get([]byte(key)) != nil {
			return errors.New("question cannot be registered")
		}
		return s.put(b, []byte(key), q)
	})
}

// Find looks up a checkpoint or closed receipt by outbound message.
func (s *Journal) Find(key string) (q *turn.QuestionCheckpoint, err error) {
	err = s.view(func(b *bolt.Bucket) error {
		var e error
		q, e = s.read(b.Get([]byte(key)))
		return e
	})
	return q, err
}

// Consume before running anything. A crash after this commit can interrupt
// the answer, but a retry can never execute the next action twice.
func (s *Journal) Consume(key, id string) (bool, error) {
	won := false
	err := s.update(func(b *bolt.Bucket) error {
		q, err := s.read(b.Get([]byte(key)))
		if err != nil || q == nil || q.ID != id || q.Continuation == nil {
			return err
		}
		won = time.Now().Before(q.Expires)
		return s.put(b, []byte(key), closed(q))
	})
	return won && err == nil, err
}

// Status reports a pending question or a retry of the original delivery.
func (s *Journal) Status(ref turn.SessionRef, turnID string) (pending, duplicate bool, err error) {
	err = s.view(func(b *bolt.Bucket) error {
		idx := b.Tx().Bucket(questionIndex)
		if idx.Get(sourceIndex(ref, turnID)) != nil {
			duplicate = true
		}
		k := idx.Get(sessionIndex(ref))
		if k == nil {
			return nil
		}
		q, err := s.read(b.Get(k))
		if err != nil {
			return err
		}
		if q == nil {
			return errors.New("missing question checkpoint")
		}
		if time.Now().Before(q.Expires) {
			pending = true
		}
		return nil
	})
	return pending, duplicate, err
}

// CancelSession closes the pending question when a conversation is reset.
func (s *Journal) CancelSession(ref turn.SessionRef) error {
	return s.update(func(b *bolt.Bucket) error {
		k := b.Tx().Bucket(questionIndex).Get(sessionIndex(ref))
		if k == nil {
			return nil
		}
		q, err := s.read(b.Get(k))
		if err != nil {
			return err
		}
		if q == nil {
			return errors.New("missing question checkpoint")
		}
		return s.put(b, bytes.Clone(k), closed(q))
	})
}
