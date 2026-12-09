package node

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/dataformat"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestProfileReviewPolicyAndOwnerControls(t *testing.T) {
	t.Parallel()
	for _, effect := range []types.Effect{types.EffectAllow, types.EffectDeny, types.EffectRequireConfirmation} {
		t.Run(string(effect), func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			n, pinned := pinnedNode(t)
			memorytest.ActivateContracts(t, n.raft, dataformat.StateVersion)
			n.cfg.MemoryProfileReview = true
			n.cfg.Compute.Roles.Review.Provider = "review"
			n.policyEngine = policy.NewEngine(n.store, n.log)
			n.policyEngine.SetDefaults([]types.PolicyRule{{ID: "fixture", Subject: "user:alice",
				Action: compute.MemoryWriteAction, Resource: profileWriteResource, Effect: effect}})
			provider := compute.NewMockProvider(compute.MockResponse{Content: `{"candidates":[{"source_seq":1,"field":"units","value":"metric","quote":"I prefer metric units."}]}`})
			n.providerRegistry = compute.NewProviderRegistry()
			n.providerRegistry.Register(compute.ProviderEntry{Label: "review", TrustTier: types.TrustPrivate, Client: provider})
			service := n.gatewayProfileMemory()
			ref := gateway.SessionRef{Channel: "slack", ChannelID: "D123", UserID: "alice"}
			if service.Generation(ctx, ref) != "" {
				t.Fatal("owner was opted in by default")
			}
			if _, err := service.Command(ctx, ref, "on", ""); err != nil {
				t.Fatal(err)
			}
			gen := service.Generation(ctx, ref)
			writer := n.newSessionStore().(*sessionStoreAdapter)
			const preference = "I prefer metric units."
			for i := 1; i <= memory.ProfileReviewInterval; i++ {
				text := preference
				if i > 1 {
					text = "Do not send unrelated text to a reviewer."
				}
				err := writer.AppendProfileTurn(ctx, ref, fmt.Sprint(i), []turn.Message{
					{Role: "user", Content: "Unrelated private recall.\n\n" + text, ConnectorProvenance: turn.ProvenanceClean},
					{Role: "assistant", Content: "Okay.", ConnectorProvenance: turn.ProvenanceClean},
				}, false, gateway.ProfileTurn{Generation: gen, Text: text, Scope: "owner", Order: uint64(i),
					EventUnix: time.Now().Unix() + 1, Complete: true})
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := n.reviewProfileOnce(ctx, memory.NewProfileReviewStore(n.raft, pinned)); err != nil {
				t.Fatal(err)
			}
			got := n.learnedProfile(ctx, "rest", "fresh-chat", "alice")
			allowed := effect == types.EffectAllow
			if (len(got) == 1) != allowed || (len(provider.Calls()) == 1) != allowed {
				t.Fatalf("policy=%s: profile = %v, calls = %d", effect, got, len(provider.Calls()))
			}
			if !allowed {
				return
			}
			if payload := provider.Calls()[0].Messages[1].Content; strings.Contains(strings.ToLower(payload), "unrelated") {
				t.Fatalf("private unrelated text reached the reviewer: %s", payload)
			}
			if got := n.learnedProfile(ctx, "rest", "fresh-chat", "bob"); len(got) != 0 {
				t.Fatalf("Alice's learned preference was visible to Bob: %v", got)
			}
			out, err := service.Command(ctx, ref, "show", "")
			if err != nil || !strings.Contains(out, "Learned (units)") {
				t.Fatalf("show = %q: %v", out, err)
			}
			if _, err := service.Command(ctx, ref, "off", ""); err != nil {
				t.Fatal(err)
			}
			if got := n.learnedProfile(ctx, "rest", "fresh-chat", "alice"); len(got) > 0 {
				t.Fatalf("opted-out profile still reached the prompt: %v", got)
			}
			if _, err := service.Command(ctx, ref, "forget", "units"); err != nil {
				t.Fatal(err)
			}
			out, err = service.Command(ctx, ref, "show", "")
			if err != nil || strings.Contains(out, "Learned (units)") {
				t.Fatalf("forgotten preference remained visible: %q, %v", out, err)
			}
		})
	}
}
