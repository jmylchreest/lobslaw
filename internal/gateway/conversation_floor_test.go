package gateway

import (
	"errors"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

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
