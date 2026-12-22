package node

import (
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
	got, err := adapter.LoadTranscript(t.Context(), gateway.SessionRef{Channel: "telegram", ChannelID: "42"})
	if err != nil || got.Summary != rec.Summary || !reflect.DeepEqual(got.SummarisedTurnIDs, []string{"tg-6", "tg-7"}) || len(got.Messages) != 1 || got.Messages[0].TurnID != "tg-7" || got.Messages[0].Seq != 3 {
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

func TestSessionSummaryAdapterWaitsForContract(t *testing.T) {
	t.Parallel()
	adapter, _ := summaryAdapterFixture(t, &lobslawv1.SessionRecord{Id: "rest:1", NextSeq: 3})
	record, rows, err := adapter.Pending(t.Context(), turn.SessionKey{Channel: "rest", ChannelID: "1"})
	if err != nil || record != nil || len(rows) != 0 {
		t.Fatalf("mixed-cluster compaction input = %v, %v, %v", record, rows, err)
	}
}

func TestSessionReplayFitsWithoutCompaction(t *testing.T) {
	for _, tc := range []struct {
		name     string
		contract uint32
		enabled  bool
	}{
		{name: "disabled", contract: 16},
		{name: "paused", contract: 15, enabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			n, _ := pinnedNode(t)
			for target := uint32(2); target <= tc.contract; target++ {
				for _, action := range []string{"prepare", "finalize"} {
					if _, err := n.raft.ChangeUpgrade(ctx, &lobslawv1.ChangeUpgradeRequest{
						Action: action, TransitionId: fmt.Sprint("contract-", target), Target: target, ExpectedEpoch: uint64(target - 2),
					}); err != nil {
						t.Fatalf("%s contract %d: %v", action, target, err)
					}
				}
			}
			n.cfg.Compute.Context.CompactEnabled = new(tc.enabled)
			n.cfg.Compute.Context.CompactKeepMessages = new(2)
			const window, exchanges = 16_384, 30
			provider := compute.NewMockProvider(compute.MockResponse{Content: "The follow-up fits."})
			var err error
			n.roleMap, err = compute.NewRoleMap(provider, nil)
			if err != nil {
				t.Fatal(err)
			}
			store := n.newSessionStore()
			ref := gateway.SessionRef{Channel: "rest", ChannelID: "replay"}
			for i := range exchanges {
				if _, err := store.Append(ctx, ref, fmt.Sprint(i), []turn.Message{
					{Role: "user", Content: strings.Repeat("What is the status of the routine checks? ", 32)},
					{Role: "assistant", Content: strings.Repeat("The routine checks passed as expected. ", 32)},
				}); err != nil {
					t.Fatal(err)
				}
			}
			compactor := n.newSessionCompactor()
			if (compactor != nil) != tc.enabled {
				t.Fatalf("compactor wired = %t", compactor != nil)
			}
			if compactor != nil {
				if folded, err := compactor.MaybeCompact(ctx, ref); err != nil || folded || len(provider.Calls()) != 0 {
					t.Fatalf("fold during contract %d: %t, %v", tc.contract, folded, err)
				}
			}
			prior, err := store.LoadTranscript(ctx, ref)
			if err != nil || prior.Summary != "" || len(prior.Messages) != exchanges*2 {
				t.Fatalf("fixture transcript: %d rows, summary %q, %v", len(prior.Messages), prior.Summary, err)
			}
			reg := compute.NewProviderRegistry()
			reg.Register(compute.ProviderEntry{Label: "main", Client: provider, ContextTokens: window})
			agent, err := compute.NewAgent(compute.AgentConfig{
				Provider: provider, Providers: reg, PrimaryLabel: "main",
				ContextBudget: compute.ContextBudgetFromConfig(n.cfg.Compute.Context), Logger: n.log,
			})
			if err != nil {
				t.Fatal(err)
			}
			const followUp = "And today?"
			resp, err := agent.Run(ctx, turn.Request{
				SystemPrompt: "Answer the user's follow-up.", Message: followUp, ConversationHistory: prior.Messages,
			})
			if err != nil || resp.Reply != "The follow-up fits." || len(provider.Calls()) != 1 {
				t.Fatalf("turn did not answer with one call: %v, %v, calls=%d", resp, err, len(provider.Calls()))
			}
			sent := provider.Calls()[0].Messages
			history := sent[1 : len(sent)-1]
			if len(history) == 0 || len(history) >= exchanges*2 || len(history)%2 != 0 ||
				history[0].Role != "user" || history[len(history)-1].Seq != exchanges*2 {
				t.Fatalf("expected a bounded suffix of complete exchanges, got %d replayed rows", len(history))
			}
			if got := resp.Messages[resp.TurnStartIndex:]; len(got) != 2 || got[0].Content != followUp {
				t.Fatalf("incorrect durable append boundary: %+v", got)
			}
			after, err := store.LoadTranscript(ctx, ref)
			if err != nil || !reflect.DeepEqual(prior, after) {
				t.Fatalf("fitting changed the durable transcript: %v", err)
			}
		})
	}
}
