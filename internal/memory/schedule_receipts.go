package memory

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/oklog/ulid/v2"
	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// The index stores references, not reminder or prompt text. Use prefixed
// encrypted entries in the existing metadata bucket so older nodes can still
// open snapshots and ignore this derived index.
const (
	chatScheduleIndexPrefix = "chat-schedule/v1/"
	chatScheduleRowPrefix   = chatScheduleIndexPrefix + "row\x00"
	chatScheduleRefPrefix   = chatScheduleIndexPrefix + "ref\x00"
)

func chatSchedulePrefix(owner, bot string) string {
	if owner == "" || strings.ContainsRune(owner, 0) || !botIDPattern.MatchString(bot) {
		return ""
	}
	return chatScheduleRowPrefix + owner + "\x00" + bot + "\x00"
}

func chatScheduleScope(id, principal, handler string, params map[string]string) string {
	bot, isBot := strings.CutPrefix(principal, "bot:")
	if !isBot || handler != turn.AgentTurnHandlerRef || params[turn.ChatScheduleTurnParam] == "" {
		return ""
	}
	if _, err := ulid.ParseStrict(id); err != nil {
		return ""
	}
	return chatSchedulePrefix(params["requested_by"], bot)
}

func chatCommitmentScope(c *pb.AgentCommitment) string {
	if c.DueAt == nil || c.Params["channel"] != "bot" || c.Owner != "bot:"+c.Params["chat_id"] {
		return ""
	}
	return chatScheduleScope(c.Id, c.Owner, c.HandlerRef, c.Params)
}

// IsChatCommitment reports whether the commitment belongs to this chat's receipts.
func IsChatCommitment(c *pb.AgentCommitment, owner, bot string) bool {
	scope := chatCommitmentScope(c)
	return scope != "" && scope == chatSchedulePrefix(owner, bot)
}

func decodeChatSchedule(bucket, id string, raw []byte) (string, proto.Message) {
	switch bucket {
	case BucketCommitments:
		c := new(pb.AgentCommitment)
		if proto.Unmarshal(raw, c) == nil && c.Id == id {
			return chatCommitmentScope(c), c
		}
	case BucketScheduledTasks:
		t := new(pb.ScheduledTaskRecord)
		if proto.Unmarshal(raw, t) == nil && t.Id == id && t.CreatedAt != nil {
			return chatScheduleScope(t.Id, t.Owner, t.HandlerRef, t.Params), t
		}
	}
	return "", nil
}

func (s *Store) updateChatSchedule(tx *bolt.Tx, bucket, id string, raw []byte) error {
	if bucket != BucketCommitments && bucket != BucketScheduledTasks {
		return nil
	}
	index := tx.Bucket([]byte(BucketRaftMeta))
	if index == nil {
		return fmt.Errorf("chat schedule index unavailable")
	}
	// A reverse entry lets deletions and scope changes evict the old key
	// without re-reading or decrypting the prior record.
	reverse := []byte(chatScheduleRefPrefix + bucket + "\x00" + id)
	var previous []byte
	if sealed := index.Get(reverse); sealed != nil {
		var err error
		previous, err = s.openStored(nil, sealed)
		if err != nil {
			return err
		}
	}
	var current []byte
	if raw != nil {
		if scope, _ := decodeChatSchedule(bucket, id, raw); scope != "" {
			current = []byte(scope + id + "\x00" + bucket)
		}
	}
	if bytes.Equal(previous, current) {
		return nil
	}
	if previous != nil {
		if err := index.Delete(previous); err != nil {
			return err
		}
	}
	if current == nil {
		return index.Delete(reverse)
	}
	marker, err := s.cipher.Seal([]byte{1})
	if err != nil {
		return err
	}
	if err := index.Put(current, marker); err != nil {
		return err
	}
	sealed, err := s.cipher.Seal(current)
	if err != nil {
		return err
	}
	return index.Put(reverse, sealed)
}

func (s *Store) rebuildChatSchedules(tx *bolt.Tx) error {
	if _, err := tx.CreateBucketIfNotExists([]byte(BucketRaftMeta)); err != nil {
		return err
	}
	if err := (&StoreBatch{store: s, tx: tx}).DeletePrefix(BucketRaftMeta, chatScheduleIndexPrefix); err != nil {
		return err
	}
	var buf []byte
	for _, bucket := range []string{BucketCommitments, BucketScheduledTasks} {
		source := tx.Bucket([]byte(bucket))
		if source == nil {
			continue
		}
		if err := source.ForEach(func(key, sealed []byte) error {
			// Legacy IDs cannot be stamped chat receipts.
			if _, err := ulid.ParseStrict(string(key)); err != nil {
				return nil
			}
			raw, err := s.openStored(buf, sealed)
			if err != nil {
				return err
			}
			buf = raw
			return s.updateChatSchedule(tx, bucket, string(key), raw)
		}); err != nil {
			return err
		}
	}
	return nil
}

// VisitChatSchedules walks at most limit of this conversation's newest records.
// The cursor seeks straight to the owner/bot range. Only selected records are
// decrypted, and each lookup sees the scheduler and index at the same revision.
func (s *Store) VisitChatSchedules(ctx context.Context, owner, bot string, limit int, visit func(proto.Message)) error {
	scope := chatSchedulePrefix(owner, bot)
	if scope == "" || limit <= 0 {
		return nil
	}
	prefix, end := []byte(scope), []byte(scope)
	end[len(end)-1]++ // scope ends with a zero delimiter
	return s.view(func(tx *bolt.Tx) error {
		index := tx.Bucket([]byte(BucketRaftMeta))
		if index == nil {
			return fmt.Errorf("chat schedule index unavailable")
		}
		cursor := index.Cursor()
		k, _ := cursor.Seek(end)
		if k == nil {
			k, _ = cursor.Last()
		} else {
			k, _ = cursor.Prev()
		}
		var buf []byte
		for ; limit > 0 && bytes.HasPrefix(k, prefix); k, _ = cursor.Prev() {
			if err := ctx.Err(); err != nil {
				return err
			}
			id, bucket, ok := strings.Cut(string(k[len(prefix):]), "\x00")
			if !ok || (bucket != BucketCommitments && bucket != BucketScheduledTasks) {
				return fmt.Errorf("invalid chat schedule reference")
			}
			source := tx.Bucket([]byte(bucket))
			if source == nil {
				return fmt.Errorf("chat schedule source bucket missing")
			}
			sealed := source.Get([]byte(id))
			raw, err := s.openStored(buf, sealed)
			if err != nil {
				return err
			}
			buf = raw
			if actual, record := decodeChatSchedule(bucket, id, raw); actual == scope {
				visit(record)
			} else {
				return fmt.Errorf("chat schedule index scope mismatch")
			}
			limit--
		}
		return nil
	})
}
