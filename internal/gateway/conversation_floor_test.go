package gateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/lifecycle"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type conversationCompactorFunc func(context.Context, SessionRef) (bool, error)

func (f conversationCompactorFunc) MaybeCompact(ctx context.Context, ref SessionRef) (bool, error) {
	return f(ctx, ref)
}

func TestConversationCoalescedCompactionRestrictions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		appends   []turn.Response
		floor     types.TrustTier
		localOnly bool
	}{
		{name: "higher_floor", appends: []turn.Response{{RoutingFloor: types.TrustPrivate}}, floor: types.TrustPrivate},
		{name: "local_only", appends: []turn.Response{{WorkRestrictions: &pb.WorkRestrictions{LocalOnly: true}}}, localOnly: true},
		{name: "higher_then_lower", appends: []turn.Response{{RoutingFloor: types.TrustLocal}, {RoutingFloor: types.TrustPrivate}}, floor: types.TrustLocal},
		{name: "lower_then_higher", appends: []turn.Response{{RoutingFloor: types.TrustPrivate}, {RoutingFloor: types.TrustLocal}}, floor: types.TrustLocal},
		{name: "local_only_then_unrestricted", appends: []turn.Response{{WorkRestrictions: &pb.WorkRestrictions{LocalOnly: true}}, {}}, localOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 2*compactionInterval)
			defer cancel()
			started, release := make(chan struct{}), make(chan struct{})
			provider := compute.NewMockProviderFunc(func(_ compute.ChatRequest, idx int) (compute.MockResponse, error) {
				if idx == 0 {
					close(started)
					select {
					case <-release:
					case <-ctx.Done():
						return compute.MockResponse{}, ctx.Err()
					}
				}
				return compute.MockResponse{Content: "summary"}, nil
			})
			summariser := compute.NewLLMSummarizer(provider, "", compute.SummarizerConfig{ProviderTrust: types.TrustPublic})
			store := newFakeSessionStore()
			type result struct {
				floor     types.TrustTier
				localOnly bool
				messages  int
				err       error
			}
			results := make(chan result, 2)
			compactor := conversationCompactorFunc(func(ctx context.Context, ref SessionRef) (bool, error) {
				transcript, err := store.LoadTranscript(ctx, ref)
				if err != nil {
					return false, fmt.Errorf("test compactor: load transcript: %w", err)
				}
				_, err = summariser.SummarizeConversation(ctx, transcript.Summary, transcript.Messages)
				results <- result{turn.RoutingFloorFrom(ctx), turn.RestrictionsFrom(ctx).GetLocalOnly(), len(transcript.Messages), err}
				return err == nil, err
			})
			background := lifecycle.NewGroup(slog.Default())
			t.Cleanup(func() {
				if err := background.Stop(context.WithoutCancel(t.Context())); err != nil {
					t.Errorf("stop compaction: %v", err)
				}
			})
			log := newConversationLog(store, compactor, ConversationConfig{Background: background}, nil)
			ref := testRef()
			log.Append(ctx, ref, "initial", []turn.Message{{Role: "user", Content: "initial transcript"}})
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("initial summariser did not start")
			}
			for i, resp := range tc.appends {
				log.Append(responseContext(ctx, &resp), ref, fmt.Sprintf("pending-%d", i), []turn.Message{{Role: "user", Content: "restricted transcript"}})
			}
			log.compactMu.Lock()
			jobs, pending := len(log.compactions), log.compactions[cacheKey(ref)].pending
			log.compactMu.Unlock()
			if jobs != 1 || !pending {
				t.Fatalf("coalesced jobs=%d pending=%v, want one pending job", jobs, pending)
			}
			close(release)
			for i := range 2 {
				select {
				case got := <-results:
					if i == 0 {
						if got.err != nil || got.floor != types.TrustUnset || got.localOnly {
							t.Fatalf("initial unrestricted fold: %+v", got)
						}
						continue
					}
					if got.floor != tc.floor || got.localOnly != tc.localOnly || got.messages != 1+len(tc.appends) || !errors.Is(got.err, compute.ErrSummaryWithheld) {
						t.Errorf("recheck: %+v; want floor=%v localOnly=%v messages=%d and summary withheld", got, tc.floor, tc.localOnly, 1+len(tc.appends))
					}
					if calls := provider.CallCount(); calls != 1 {
						t.Errorf("public provider called %d times, want only the initial unrestricted call", calls)
					}
				case <-ctx.Done():
					t.Fatal("compaction did not recheck")
				}
			}
		})
	}
}

func TestConversationResponseContextWithholdsAuxiliaryProviders(t *testing.T) {
	t.Parallel()
	ctx := responseContext(t.Context(), &turn.Response{RoutingFloor: types.TrustLocal})
	public := compute.NewMockProvider(compute.MockResponse{Content: "leaked"})
	_, err := compute.NewLLMSummarizer(public, "", compute.SummarizerConfig{ProviderTrust: types.TrustPublic}).SummarizeConversation(ctx, "", []compute.Message{{Role: "user", Content: "private"}})
	if !errors.Is(err, compute.ErrSummaryWithheld) || public.CallCount() != 0 {
		t.Fatalf("summariser disclosed: calls=%d err=%v", public.CallCount(), err)
	}
	title, err := compute.NewLLMTitler(public, "", types.TrustPublic, 0).Title(ctx, "private")
	if err != nil || title != "" || public.CallCount() != 0 {
		t.Fatalf("titler disclosed: calls=%d err=%v", public.CallCount(), err)
	}
}
