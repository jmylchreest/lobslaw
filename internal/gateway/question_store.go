package gateway

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// One encrypted checkpoint per outbound message. Resolved and expired
// questions retain only a receipt so redeliveries cannot start a new turn.
type channelQuestion struct {
	ID                   string
	Text                 string
	Expires              time.Time
	Session              SessionRef
	Team, Sender, TurnID string
	Choices              []string
	Start                int
	Caps                 turn.BudgetCaps
	Continuation         []byte
}

type questionStore struct {
	path   string
	cipher *crypto.Cipher
	runner turn.QuestionRunner
}

var questionBucket = []byte("questions-v1")
var questionIndex = []byte("question-index-v1")

const maxQuestionRecords = 1024

// Only opaque digests appear in the index. An ordinary DM must not decrypt
// all the other users' checkpoints just to see whether this session is busy.
func sessionIndex(ref SessionRef) []byte {
	return []byte(chatTurnKey(cacheKey(ref), ref.UserID))
}

func sourceIndex(ref SessionRef, turnID string) []byte {
	return []byte("source-" + chatTurnKey(string(sessionIndex(ref)), turnID))
}

// The bot token scopes the journal to one installation. Token rotation
// invalidates pending questions. No token or answer is written to the journal.
func openQuestions(dir, channel, token string, runner turn.Runner) (*questionStore, error) {
	if dir == "" {
		return nil, nil
	}
	qr, ok := runner.(turn.QuestionRunner)
	if !ok {
		return nil, errors.New("channel questions require local compute")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	key := sha256.Sum256([]byte("hob/channel-questions/v1/" + channel + "/" + token))
	cipher, err := crypto.NewCipher(crypto.Key(key))
	if err != nil {
		return nil, err
	}
	s := &questionStore{path: filepath.Join(dir, chatTurnKey(channel, token)+".db"), cipher: cipher, runner: qr}
	return s, s.update(func(b *bolt.Bucket) error { _, err := s.prune(b); return err })
}

// Each transaction closes before any network or model call. bbolt also
// serialises a callback with a reconnecting handler on the same gateway.
func (s *questionStore) update(f func(*bolt.Bucket) error) error {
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
func (s *questionStore) view(f func(*bolt.Bucket) error) error {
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

func (s *questionStore) read(raw []byte) (*channelQuestion, error) {
	if raw == nil {
		return nil, nil
	}
	data, err := s.cipher.OpenTo(nil, raw)
	if err != nil {
		return nil, err
	}
	var q channelQuestion
	if err := json.Unmarshal(data, &q); err != nil {
		return nil, err
	}
	return &q, nil
}

func (s *questionStore) put(b *bolt.Bucket, key []byte, q *channelQuestion) error {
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

func (q *channelQuestion) closed() *channelQuestion {
	return &channelQuestion{ID: q.ID, Expires: q.Expires, Session: q.Session, TurnID: q.TurnID, Sender: q.Sender, Team: q.Team}
}

func (s *questionStore) prune(b *bolt.Bucket) (int, error) {
	expired := make(map[string]*channelQuestion)
	removed := make(map[string]*channelQuestion)
	active := 0
	now := time.Now()
	err := b.ForEach(func(k, v []byte) error {
		q, err := s.read(v)
		if err != nil {
			return err
		}
		switch {
		case now.After(q.Expires.Add(chatTurnTTL)):
			removed[string(k)] = q
		case q.Continuation == nil:
		case !now.Before(q.Expires):
			expired[string(k)] = q.closed()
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

func (s *questionStore) save(key string, q *channelQuestion) error {
	if len(q.Continuation) > chatTurnMaxBytes {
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
		if active >= chatTurnMaxActive || b.Stats().KeyN >= maxQuestionRecords || b.Get([]byte(key)) != nil {
			return errors.New("question cannot be registered")
		}
		return s.put(b, []byte(key), q)
	})
}

func (s *questionStore) find(key string) (q *channelQuestion, err error) {
	if s == nil {
		return nil, nil
	}
	err = s.view(func(b *bolt.Bucket) error {
		var e error
		q, e = s.read(b.Get([]byte(key)))
		return e
	})
	return q, err
}

// Consume before running anything. A crash after this commit can interrupt
// the answer, but a retry can never execute the next action twice.
func (s *questionStore) consume(key, id string) (bool, error) {
	won := false
	err := s.update(func(b *bolt.Bucket) error {
		q, err := s.read(b.Get([]byte(key)))
		if err != nil || q == nil || q.ID != id || q.Continuation == nil {
			return err
		}
		won = time.Now().Before(q.Expires)
		return s.put(b, []byte(key), q.closed())
	})
	return won && err == nil, err
}

func (q *channelQuestion) restore(caps turn.BudgetCaps) (*Continuation, error) {
	var wire pb.Continuation
	if err := proto.Unmarshal(q.Continuation, &wire); err != nil {
		return nil, err
	}
	c, err := turn.DecodeContinuation(&wire, caps)
	if err != nil {
		return nil, err
	}
	if c.Request.SharedConversation || c.Request.Claims == nil || q.Start < 0 || q.Start >= len(c.Messages) {
		return nil, errors.New("invalid question checkpoint")
	}
	c.Request.Channel, c.Request.ChannelID, c.Request.TurnID = q.Session.Channel, q.Session.ChannelID, q.TurnID
	return c, nil
}

// A later message must not silently become an answer or interleave with
// a paused transcript. The original delivery may itself be retried.
func (s *questionStore) blocked(ref SessionRef, turnID string) string {
	if s == nil {
		return ""
	}
	notice := ""
	err := s.view(func(b *bolt.Bucket) error {
		idx := b.Tx().Bucket(questionIndex)
		if idx.Get(sourceIndex(ref, turnID)) != nil {
			notice = questionClosed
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
			notice = questionPending
		}
		return nil
	})
	if err != nil {
		return questionUnavailable
	}
	return notice
}

func (s *questionStore) cancelSession(ref SessionRef) error {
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
		return s.put(b, bytes.Clone(k), q.closed())
	})
}
