package memory

import (
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestSessionSearchWithholdsLocalOnly(t *testing.T) {
	t.Parallel()
	s := testSessionService(t, 0)
	activateProvenanceContract(t, &Service{raft: s.raft, store: s.store}, contractLocalOnly)
	ctx := turn.WithRestrictions(t.Context(), &pb.WorkRestrictions{LocalOnly: true})
	for _, restricted := range []bool{false, true} {
		appendCtx, id := t.Context(), "public"
		if restricted {
			appendCtx, id = ctx, "local"
		}
		if _, err := s.Append(appendCtx, SessionRef{Channel: "rest", ChannelID: id}, id, []TranscriptMessage{userMsg("needle")}); err != nil {
			t.Fatal(err)
		}
	}
	for _, restricted := range []bool{false, true} {
		searchCtx, want := t.Context(), 1
		if restricted {
			searchCtx, want = ctx, 2
		}
		hits, err := s.SearchTranscripts(searchCtx, SessionSearchQuery{Text: "needle"})
		if err != nil || len(hits) != want {
			t.Fatalf("local-only=%v: hits=%v err=%v, want %d", restricted, hits, err, want)
		}
	}
}

func TestSessionTranscriptRestoresLocalOnly(t *testing.T) {
	t.Parallel()
	s := testSessionService(t, 0)
	activateProvenanceContract(t, &Service{raft: s.raft, store: s.store}, contractLocalOnly)
	ref := SessionRef{Channel: "rest", ChannelID: "sticky"}
	transcript, err := s.LoadTranscript(t.Context(), ref)
	if err != nil || transcript.LocalOnly || transcript.Record != nil {
		t.Fatalf("missing transcript: %+v %v", transcript, err)
	}
	ctx := turn.WithRestrictions(t.Context(), &pb.WorkRestrictions{LocalOnly: true})
	if _, err := s.Append(ctx, ref, "one", []TranscriptMessage{userMsg("private")}); err != nil {
		t.Fatal(err)
	}
	reopened := NewSessionService(s.raft, s.store, SessionConfig{})
	transcript, err = reopened.LoadTranscript(t.Context(), ref)
	if err != nil || !transcript.LocalOnly || len(transcript.Messages) != 1 {
		t.Fatalf("reopened transcript lost local-only: %+v %v", transcript, err)
	}
	if err := s.Forget(t.Context(), ref); err != nil {
		t.Fatal(err)
	}
	transcript, err = reopened.LoadTranscript(t.Context(), ref)
	if err != nil || transcript.LocalOnly {
		t.Fatalf("forgotten transcript: %+v %v", transcript, err)
	}
}
