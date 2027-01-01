package memory

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// Expiry precedes ID so polling can seek past expired decisions without reading history.
func waitingTaskPrefix(owner string) string {
	return "waiting/" + hex.EncodeToString([]byte(owner)) + "/"
}

func waitingTaskKey(id string, task *pb.TaskApprovalRecord) []byte {
	if task.State != pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING || task.Owner == "" {
		return nil
	}
	return []byte(fmt.Sprintf("%s%020d/%s", waitingTaskPrefix(task.Owner), task.ExpiresAt.AsTime().Unix(), id))
}

func (s *Store) forEachWaitingTask(ctx context.Context, owner, after string, now time.Time, fn func(string, []byte) error) error {
	return s.view(func(tx *bolt.Tx) error {
		index := tx.Bucket([]byte(bucketWaitingTasks))
		if index == nil {
			return fmt.Errorf("waiting task index unavailable")
		}
		prefix := waitingTaskPrefix(owner)
		cursor := index.Cursor()
		var ids []string
		for key, _ := cursor.Seek([]byte(fmt.Sprintf("%s%020d/", prefix, now.Unix()))); key != nil && bytes.HasPrefix(key, []byte(prefix)); key, _ = cursor.Next() {
			if err := ctx.Err(); err != nil {
				return err
			}
			_, id, ok := strings.Cut(string(key[len(prefix):]), "/")
			if !ok {
				return fmt.Errorf("invalid waiting task index")
			}
			if id > after {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return err
			}
			sealed := tx.Bucket([]byte(BucketTaskApprovals)).Get([]byte(id))
			if sealed == nil {
				return fmt.Errorf("waiting task index references missing task")
			}
			raw, err := s.openStored(nil, sealed)
			if err != nil {
				return fmt.Errorf("decrypt waiting task: %w", err)
			}
			if err := fn(id, raw); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) updateWaitingTaskIndex(tx *bolt.Tx, id string, raw []byte) error {
	index := tx.Bucket([]byte(bucketWaitingTasks))
	if index == nil {
		return fmt.Errorf("waiting task index unavailable")
	}
	if sealed := tx.Bucket([]byte(BucketTaskApprovals)).Get([]byte(id)); sealed != nil {
		previous, err := s.openStored(nil, sealed)
		if err != nil {
			return fmt.Errorf("decrypt previous waiting task: %w", err)
		}
		if err := changeWaitingTaskIndex(index, id, previous, true); err != nil {
			return err
		}
	}
	if raw == nil {
		return nil
	}
	return changeWaitingTaskIndex(index, id, raw, false)
}

func changeWaitingTaskIndex(index *bolt.Bucket, id string, raw []byte, remove bool) error {
	var task pb.TaskApprovalRecord
	if err := proto.Unmarshal(raw, &task); err != nil {
		return fmt.Errorf("decode waiting task: %w", err)
	}
	if key := waitingTaskKey(id, &task); key != nil {
		var err error
		if remove {
			err = index.Delete(key)
		} else {
			err = index.Put(key, nil)
		}
		if err != nil {
			return fmt.Errorf("update waiting task index: %w", err)
		}
	}
	return nil
}

// Rebuild at open and restore because older binaries do not maintain these derived markers.
func (s *Store) rebuildWaitingTasks(tx *bolt.Tx) error {
	if tx.Bucket([]byte(bucketWaitingTasks)) != nil {
		if err := tx.DeleteBucket([]byte(bucketWaitingTasks)); err != nil {
			return err
		}
	}
	index, err := tx.CreateBucket([]byte(bucketWaitingTasks))
	if err != nil {
		return err
	}
	return tx.Bucket([]byte(BucketTaskApprovals)).ForEach(func(id, sealed []byte) error {
		raw, err := s.openStored(nil, sealed)
		if err != nil {
			return fmt.Errorf("decrypt waiting task: %w", err)
		}
		return changeWaitingTaskIndex(index, string(id), raw, false)
	})
}
