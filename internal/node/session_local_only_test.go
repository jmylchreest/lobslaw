package node

import (
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestSessionTranscriptAdapterRestoresLocalOnly(t *testing.T) {
	t.Parallel()
	_, store := summaryAdapterFixture(t, &pb.SessionRecord{Id: "rest:sticky", Channel: "rest", ChannelId: "sticky", LocalOnly: true, FirstSeq: 1, NextSeq: 1})
	adapter := &sessionStoreAdapter{inner: memory.NewSessionService(nil, store, memory.SessionConfig{})}
	transcript, err := adapter.LoadTranscript(t.Context(), gateway.SessionRef{Channel: "rest", ChannelID: "sticky"})
	if err != nil || !transcript.LocalOnly {
		t.Fatalf("adapter dropped local-only: %+v %v", transcript, err)
	}
}

func TestSessionCompactorRestoresStoredRoutingFloor(t *testing.T) {
	t.Parallel()

	for _, sumTier := range []types.TrustTier{types.TrustPrivate, types.TrustLocal} {
		t.Run(sumTier.String(), func(t *testing.T) {
			n, _ := pinnedNode(t)
			memorytest.ActivateContracts(t, n.raft, memory.ContractSessionFloor)
			sessions := memory.NewSessionService(n.raft, n.store, memory.SessionConfig{})
			ref := memory.SessionRef{Channel: "rest", ChannelID: "floor"}
			ctx := turn.WithRoutingFloor(t.Context(), types.TrustLocal)
			if _, err := sessions.Append(ctx, ref, "old", []memory.TranscriptMessage{{Role: "user", Content: "secret"}}); err != nil {
				t.Fatal(err)
			}
			if _, err := sessions.Append(t.Context(), ref, "new", []memory.TranscriptMessage{{Role: "user", Content: "tail"}}); err != nil {
				t.Fatal(err)
			}
			sum := compute.NewMockProvider(compute.MockResponse{Content: "safe summary"})
			tit := compute.NewMockProvider(compute.MockResponse{Content: "unsafe title"})
			adapter := &sessionSummaryAdapter{inner: sessions}
			compactor := compute.NewCompactor(adapter, compute.NewLLMSummarizer(sum, "", compute.SummarizerConfig{ProviderTrust: sumTier}), compute.CompactorConfig{
				KeepMessages: 1, TriggerTokens: 1, Titler: compute.NewLLMTitler(tit, "", types.TrustPrivate, 0),
			})
			key := turn.SessionKey{Channel: ref.Channel, ChannelID: ref.ChannelID}
			ran, err := compactor.MaybeCompact(t.Context(), key)
			want := 0
			if sumTier == types.TrustLocal {
				want = 1
			}
			if err != nil || ran != (want == 1) || sum.CallCount() != want || tit.CallCount() != 0 {
				t.Fatalf("ran=%v err=%v summary calls=%d title calls=%d", ran, err, sum.CallCount(), tit.CallCount())
			}
			record, _, err := adapter.Pending(t.Context(), key)
			if err != nil || record.GetRoutingFloor() != "local" || record.GetTitle() != "" || (record.GetSummary() != "") != ran {
				t.Fatalf("stored fold: %v, %v", record, err)
			}
		})
	}
}
