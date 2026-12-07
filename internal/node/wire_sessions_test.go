package node

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// The gateway decides whether to warn or shrug based on this
// translation; if it breaks, every follower-hosted turn logs a scary
// warning for entirely normal behaviour.
func TestTranslateSessionErrMapsNotLeader(t *testing.T) {
	t.Parallel()
	err := translateSessionErr(fmt.Errorf("%w; current leader is 10.0.0.2:7000", memory.ErrNotLeader))
	if !errors.Is(err, gateway.ErrSessionUnavailable) {
		t.Fatalf("got %v, want it to wrap gateway.ErrSessionUnavailable", err)
	}
	// The leader hint has to survive — it's how an operator finds the
	// node to retry against.
	if got := err.Error(); !strings.Contains(got, "10.0.0.2:7000") {
		t.Errorf("leader address lost from %q", got)
	}
}

func TestTranslateSessionErrPassesThroughOtherErrors(t *testing.T) {
	t.Parallel()
	boom := errors.New("bbolt: disk full")
	err := translateSessionErr(boom)
	if errors.Is(err, gateway.ErrSessionUnavailable) {
		t.Error("a real failure was misreported as a leadership issue")
	}
	if !errors.Is(err, boom) {
		t.Errorf("original error lost: %v", err)
	}
}

func TestTranslateSessionErrNilIsNil(t *testing.T) {
	t.Parallel()
	if err := translateSessionErr(nil); err != nil {
		t.Errorf("got %v, want nil", err)
	}
}

func TestToolCallConversionRoundTrips(t *testing.T) {
	t.Parallel()
	in := []compute.ToolCall{
		{ID: "call_1", Name: "shell_command", Arguments: `{"cmd":"ls"}`},
		{ID: "call_2", Name: "read_file", Arguments: `{"path":"/tmp/x"}`},
	}
	got := toComputeToolCalls(toTranscriptToolCalls(in))
	if len(got) != len(in) {
		t.Fatalf("got %d tool calls, want %d", len(got), len(in))
	}
	for i := range in {
		if got[i] != in[i] {
			t.Errorf("tool call %d = %+v, want %+v", i, got[i], in[i])
		}
	}
}

func TestToolCallConversionNilStaysNil(t *testing.T) {
	t.Parallel()
	if got := toTranscriptToolCalls(nil); got != nil {
		t.Errorf("got %+v, want nil", got)
	}
	if got := toComputeToolCalls(nil); got != nil {
		t.Errorf("got %+v, want nil", got)
	}
}

func TestTranscriptConversionPreservesSupersedeTurnID(t *testing.T) {
	t.Parallel()
	msgs := toComputeMessages([]memory.TranscriptMessage{{TurnID: "tg-7", Role: "user", Content: "corrected"}})
	if len(msgs) != 1 || msgs[0].TurnID != "tg-7" {
		t.Fatalf("turn identity lost: %+v", msgs)
	}
}

func TestTelegramTranscriptAdapterPreservesSummaryCoverage(t *testing.T) {
	t.Parallel()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.OpenStore(filepath.Join(t.TempDir(), "state.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	rec := &lobslawv1.SessionRecord{Id: "telegram:42", Channel: "telegram", ChannelId: "42", FirstSeq: 1, NextSeq: 4, Summary: "earlier context", SummaryThroughSeq: 2}
	put := func(bucket string, id string, msg proto.Message) {
		t.Helper()
		raw, err := proto.Marshal(msg)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Put(bucket, id, raw); err != nil {
			t.Fatal(err)
		}
	}
	put(memory.BucketSessions, rec.Id, rec)
	for seq, turnID := range []string{"tg-6", "tg-7", "tg-7"} {
		put(memory.BucketSessionMessages, fmt.Sprintf("telegram:42:%020d", seq+1), &lobslawv1.SessionMessage{Seq: uint64(seq + 1), TurnId: turnID, Role: "user", Content: turnID})
	}
	adapter := &sessionStoreAdapter{inner: memory.NewSessionService(nil, store, memory.SessionConfig{})}
	got, err := adapter.LoadTranscript(t.Context(), gateway.SessionRef{Channel: "telegram", ChannelID: "42"}, 1)
	if err != nil || got.Summary != rec.Summary || !reflect.DeepEqual(got.SummarisedTurnIDs, []string{"tg-6", "tg-7"}) || len(got.Messages) != 1 || got.Messages[0].TurnID != "tg-7" {
		t.Fatalf("summary coverage was lost: %+v, %v", got, err)
	}
}

func summaryAdapterFixture(t *testing.T, rec *lobslawv1.SessionRecord) (*sessionSummaryAdapter, *memory.Store) {
	t.Helper()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.OpenStore(filepath.Join(t.TempDir(), "state.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if rec != nil {
		raw, err := proto.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Put(memory.BucketSessions, rec.Id, raw); err != nil {
			t.Fatal(err)
		}
	}
	return &sessionSummaryAdapter{inner: memory.NewSessionService(nil, store, memory.SessionConfig{})}, store
}

func TestSessionSummaryAdapterMetadataDoesNotDecodeMessages(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		rec  *lobslawv1.SessionRecord
	}{
		{"missing", nil},
		{"legacy unknown", &lobslawv1.SessionRecord{Id: "rest:1", NextSeq: 2}},
		{"derived and exposed", &lobslawv1.SessionRecord{Id: "rest:1", FirstSeq: 2, NextSeq: 5, SummaryThroughSeq: 3, Summary: "earlier context", Title: "A title", ConnectorProvenance: turn.ProvenanceDerived, UntrustedExposure: true}},
		{"clean", &lobslawv1.SessionRecord{Id: "rest:1", NextSeq: 2, ConnectorProvenance: turn.ProvenanceClean}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			adapter, store := summaryAdapterFixture(t, tc.rec)
			key := turn.SessionKey{Channel: "rest", ChannelID: "1"}
			want, err := adapter.inner.LoadTranscript(t.Context(), toMemoryKey(key))
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Put(memory.BucketSessionMessages, "rest:1:00000000000000000001", []byte{0xff}); err != nil {
				t.Fatal(err)
			}
			summary, provenance, exposed, through, next, err := adapter.Pending(t.Context(), key)
			if err != nil || summary != want.Summary || provenance != want.ConnectorProvenance || exposed != want.UntrustedExposure || through != want.SummaryThroughSeq || next != want.NextSeq {
				t.Errorf("Pending = %q, %v, %v, %d, %d, %v; want %+v", summary, provenance, exposed, through, next, err, want)
			}
			title, err := adapter.Title(t.Context(), key)
			if err != nil || title != want.Title {
				t.Errorf("Title = %q, %v; want %q", title, err, want.Title)
			}
		})
	}
}

type unexpectedCompactionSummarizer struct {
	t *testing.T
}

func (s unexpectedCompactionSummarizer) SummarizeConversation(context.Context, string, []compute.Message) (string, error) {
	s.t.Error("idle poll called the summariser")
	return "", errors.New("unexpected compaction")
}

func TestSessionSummaryAdapterIdlePollDoesNotDecodeMessages(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		next    uint64
		through uint64
	}{
		{"within verbatim window", 2, 0},
		{"already summarised", 100, 97},
	} {
		t.Run(tc.name, func(t *testing.T) {
			adapter, store := summaryAdapterFixture(t, &lobslawv1.SessionRecord{Id: "rest:1", NextSeq: tc.next, SummaryThroughSeq: tc.through})
			if err := store.Put(memory.BucketSessionMessages, "rest:1:00000000000000000001", []byte{0xff}); err != nil {
				t.Fatal(err)
			}
			compactor := compute.NewCompactor(adapter, unexpectedCompactionSummarizer{t}, compute.CompactorConfig{KeepMessages: 2})
			compacted, err := compactor.MaybeCompact(t.Context(), turn.SessionKey{Channel: "rest", ChannelID: "1"})
			if err != nil || compacted {
				t.Fatalf("idle poll = %v, %v; want false, nil", compacted, err)
			}
		})
	}
}
