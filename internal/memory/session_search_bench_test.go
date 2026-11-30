package memory

import (
	"fmt"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// seedTranscripts writes sessions straight into the store, so the benchmark
// measures the search rather than raft.
func seedTranscripts(b *testing.B, s *Store, sessions, perSession int) {
	b.Helper()
	now := time.Now()
	for i := range sessions {
		id := fmt.Sprintf("rest:s%04d", i)
		rec := &lobslawv1.SessionRecord{
			Id: id, Channel: "rest", ChannelId: fmt.Sprintf("s%04d", i), UserId: "alice",
			NextSeq:   uint64(perSession),
			UpdatedAt: timestamppb.New(now.Add(-time.Duration(i) * time.Hour)),
		}
		raw, err := proto.Marshal(rec)
		if err != nil {
			b.Fatal(err)
		}
		if err := s.Put(BucketSessions, id, raw); err != nil {
			b.Fatal(err)
		}
		for seq := range perSession {
			content := "we talked about the weather and lunch plans for the week ahead"
			// One message in ten matches, so ranking has real work to do.
			if seq%10 == 0 {
				content = fmt.Sprintf("the docker-compose up step failed on host %d with a timeout", seq)
			}
			msg := &lobslawv1.SessionMessage{SessionId: id, Seq: uint64(seq), Role: "user", Content: content, TurnId: "tg-1"}
			raw, err := proto.Marshal(msg)
			if err != nil {
				b.Fatal(err)
			}
			if err := s.Put(BucketSessionMessages, sessionMessageKey(id, uint64(seq)), raw); err != nil {
				b.Fatal(err)
			}
		}
	}
}

// BenchmarkSearchTranscripts measures transcript search over a corpus of
// sessions x messages.
func BenchmarkSearchTranscripts(b *testing.B) {
	for _, size := range []struct{ sessions, perSession int }{{20, 100}, {100, 100}} {
		b.Run(fmt.Sprintf("sessions=%d/messages=%d", size.sessions, size.perSession), func(b *testing.B) {
			s := benchStore(b)
			seedTranscripts(b, s, size.sessions, size.perSession)
			svc := NewSessionService(nil, s, SessionConfig{})
			b.ReportAllocs()
			for b.Loop() {
				hits, err := svc.SearchTranscripts(b.Context(), SessionSearchQuery{Text: "docker-compose up"})
				if err != nil {
					b.Fatal(err)
				}
				if len(hits) == 0 {
					b.Fatal("no hits")
				}
			}
		})
	}
}
