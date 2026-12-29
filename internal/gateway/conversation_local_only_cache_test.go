package gateway

import (
	"errors"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestConversationLocalOnlySurvivesLagAndFailedWrites(t *testing.T) {
	t.Parallel()
	for _, failed := range []bool{false, true} {
		store := &laggingSessionStore{}
		if failed {
			store.appendErr = ErrSessionUnavailable
		}
		log := newConversationLog(store, nil, ConversationConfig{CacheMessages: 1}, nil)
		ref := testRef()
		ctx := responseContext(t.Context(), &turn.Response{WorkRestrictions: &pb.WorkRestrictions{LocalOnly: true}})
		log.Append(ctx, ref, "private", []turn.Message{{Role: "user", Content: "private"}})
		log.Append(t.Context(), ref, "later", []turn.Message{{Role: "assistant", Content: "later"}})
		for _, unavailable := range []bool{false, true} {
			if unavailable {
				store.loadErr = errors.New("store failed")
			}
			transcript := log.Load(t.Context(), ref)
			if !transcript.LocalOnly || len(transcript.Messages) != 1 {
				t.Fatalf("failed=%v unavailable=%v: %+v", failed, unavailable, transcript)
			}
		}
		log.cache.mu.Lock()
		log.cache.buckets[cacheKey(ref)].lastUsed = time.Now().Add(-2 * log.cache.ttl)
		log.cache.mu.Unlock()
		transcript := log.Load(t.Context(), ref)
		if transcript.LocalOnly || len(transcript.Messages) != 0 {
			t.Fatalf("expired cache retained state: %+v", transcript)
		}
	}
}

func TestConversationDurableLocalOnlySurvivesReadFailure(t *testing.T) {
	t.Parallel()
	store := &laggingSessionStore{transcript: Transcript{LocalOnly: true, Messages: []turn.Message{{Role: "user", Content: "private"}}}}
	log := newConversationLog(store, nil, ConversationConfig{}, nil)
	ref := testRef()
	if !log.Load(t.Context(), ref).LocalOnly {
		t.Fatal("durable marker dropped")
	}
	log.Append(t.Context(), ref, "later", []turn.Message{{Role: "assistant", Content: "later"}})
	store.loadErr = ErrSessionUnavailable
	if !log.Load(t.Context(), ref).LocalOnly {
		t.Fatal("fallback dropped durable marker")
	}
	log.cache.Forget(cacheKey(ref))
	if transcript := log.Load(t.Context(), ref); transcript.LocalOnly || len(transcript.Messages) != 0 {
		t.Fatalf("forget retained state: %+v", transcript)
	}
}
