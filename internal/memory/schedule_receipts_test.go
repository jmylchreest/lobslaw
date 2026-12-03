package memory

import (
	"slices"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/ids"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func stampedChatReminder(owner, bot, id string, due time.Time) *pb.AgentCommitment {
	return &pb.AgentCommitment{
		Id: id, Owner: "bot:" + bot, HandlerRef: turn.AgentTurnHandlerRef, DueAt: timestamppb.New(due),
		Params: map[string]string{"channel": "bot", "chat_id": bot, "requested_by": owner, turn.ChatScheduleTurnParam: "chat-turn"},
	}
}

func TestChatScheduleIndexSeeksByOwnerAndBotAndStopsAtLimit(t *testing.T) {
	s, path := newTestStore(t)
	const owner, bot = "user:alice", "fern"
	older := stampedChatReminder(owner, bot, ids.New(), fixedNow())
	seedCommitment(t, s, older)
	latestReminder := stampedChatReminder(owner, bot, ids.New(), fixedNow())
	seedCommitment(t, s, latestReminder)
	routine := &pb.ScheduledTaskRecord{
		Id: ids.New(), Owner: "bot:" + bot, HandlerRef: turn.AgentTurnHandlerRef, CreatedAt: timestamppb.New(fixedNow()),
		Params: map[string]string{"requested_by": owner, turn.ChatScheduleTurnParam: "chat-turn"},
	}
	putRaw(t, s, BucketScheduledTasks, routine.Id, routine)
	foreignBot := stampedChatReminder(owner, "pip", ids.New(), fixedNow())
	foreignOwner := stampedChatReminder("user:bob", bot, ids.New(), fixedNow())
	seedCommitment(t, s, foreignBot)
	seedCommitment(t, s, foreignOwner)

	// Reopening an image from before the index existed backfills its receipts.
	if err := s.Batch(func(batch *StoreBatch) error { return batch.DeletePrefix(BucketRaftMeta, chatScheduleIndexPrefix) }); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := OpenStore(path, s.key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })

	// A read must not touch another conversation or an older row outside
	// the requested page. Poison those values after the index is built.
	if err := next.update(func(tx *bolt.Tx) error {
		primary := tx.Bucket([]byte(BucketCommitments))
		for _, id := range []string{older.Id, foreignBot.Id, foreignOwner.Id} {
			if err := primary.Put([]byte(id), []byte("unreadable")); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	visit := func(owner, bot string, limit int) []string {
		t.Helper()
		var seen []string
		if err := next.VisitChatSchedules(t.Context(), owner, bot, limit, func(record proto.Message) {
			seen = append(seen, record.(interface{ GetId() string }).GetId())
		}); err != nil {
			t.Fatal(err)
		}
		return seen
	}
	if got := visit(owner, bot, 2); !slices.Equal(got, []string{routine.Id, latestReminder.Id}) {
		t.Fatalf("wrong newest page: %v", got)
	}
	// A rewrite that changes the requester must remove the old scope, and
	// deletions must evict the indexed reference in the same transaction.
	routine.Params["requested_by"] = "user:carol"
	putRaw(t, next, BucketScheduledTasks, routine.Id, routine)
	if got := visit(owner, bot, 1); !slices.Equal(got, []string{latestReminder.Id}) {
		t.Fatalf("old requester retained receipt: %v", got)
	}
	if got := visit("user:carol", bot, 2); !slices.Equal(got, []string{routine.Id}) {
		t.Fatalf("new requester missing receipt: %v", got)
	}
	if err := next.Delete(BucketScheduledTasks, routine.Id); err != nil {
		t.Fatal(err)
	}
	if got := visit("user:carol", bot, 2); len(got) != 0 {
		t.Fatalf("deleted routine still indexed: %v", got)
	}
}
