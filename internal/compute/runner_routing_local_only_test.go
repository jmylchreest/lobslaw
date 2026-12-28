package compute

import (
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// chainAgent runs whole turns through a real resolver: providers in order, the first is the primary.
func chainAgent(t *testing.T, entries []localOnlyEntry, chains ...config.ChainConfig) (*Agent, *[]string) {
	t.Helper()
	calls := &[]string{}
	reg := NewProviderRegistry()
	cfg := &config.ComputeConfig{Chains: chains}
	for _, e := range entries {
		reg.Register(ProviderEntry{Label: e.label, TrustTier: e.tier, Backup: e.backup, Client: &scriptedProvider{label: e.label, err: e.err, calls: calls}})
		cfg.Providers = append(cfg.Providers, config.ProviderConfig{Label: e.label, Endpoint: "https://example.invalid", Model: e.label, TrustTier: e.tier})
	}
	resolver, err := NewResolver(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &Agent{cfg: AgentConfig{
		Provider:     &scriptedProvider{label: "unused", calls: calls},
		Providers:    reg,
		PrimaryLabel: entries[0].label,
		Resolver:     resolver,
		MaxToolLoops: DefaultMaxToolLoops,
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	}}, calls
}

func runTurn(t *testing.T, a *Agent, localOnly bool, req ProcessMessageRequest) (*ProcessMessageResponse, error) {
	t.Helper()
	budget, err := NewTurnBudget(BudgetCaps{})
	if err != nil {
		t.Fatal(err)
	}
	req.Message, req.Budget = "hello", budget
	ctx := t.Context()
	if localOnly {
		ctx = turn.WithRestrictions(ctx, &pb.WorkRestrictions{LocalOnly: true})
	}
	return a.RunToolCallLoop(ctx, req)
}

// A chain with a public step is not selected under local-only, even when its first step is local; pub stays the primary.
func TestRunnerMixedChainUnderLocalOnly(t *testing.T) {
	t.Parallel()
	mixed := config.ChainConfig{Label: "mixed", Trigger: config.ChainTriggerConfig{MinComplexity: 70}, Steps: []config.ChainStepConfig{{Provider: "loc"}, {Provider: "pub"}}}
	for _, tc := range []struct {
		name string
		req  ProcessMessageRequest
	}{
		{name: "named", req: ProcessMessageRequest{Bot: &BotProfile{ID: "house", ModelRole: "mixed"}}},
		{name: "hinted", req: ProcessMessageRequest{Hint: HintDeep}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			entries := []localOnlyEntry{{label: "pub", tier: types.TrustPublic}, {label: "loc", tier: types.TrustLocal}}

			a, calls := chainAgent(t, entries, mixed)
			resp, err := runTurn(t, a, false, tc.req)
			if err != nil || !slices.Equal(*calls, []string{"loc", "pub"}) || !strings.Contains(resp.Reply, "pub") {
				t.Fatalf("unrestricted: calls = %v, err = %v; want the chain loc then pub", *calls, err)
			}

			a, calls = chainAgent(t, entries, mixed)
			_, err = runTurn(t, a, true, tc.req)
			var below *ErrBelowTrustFloor
			if !errors.As(err, &below) || !below.LocalOnly || len(*calls) != 0 {
				t.Fatalf("local-only: calls = %v, err = %v; want a local-only refusal and no calls", *calls, err)
			}
		})
	}
}

// An all-local chain whose second step fails keeps the first step's reply rather than failing over to a public backup.
func TestRunnerAllLocalChainWithPublicBackup(t *testing.T) {
	t.Parallel()
	entries := []localOnlyEntry{
		{label: "l1", tier: types.TrustLocal},
		{label: "l2", tier: types.TrustLocal, backup: "backup", err: Transient(errors.New("down"))},
		{label: "backup", tier: types.TrustPublic},
	}
	chain := config.ChainConfig{Label: "local", Steps: []config.ChainStepConfig{{Provider: "l1"}, {Provider: "l2", Role: "reviewer"}}}
	req := ProcessMessageRequest{Bot: &BotProfile{ID: "house", ModelRole: "local"}}

	a, calls := chainAgent(t, entries, chain)
	resp, err := runTurn(t, a, false, req)
	if err != nil || !slices.Equal(*calls, []string{"l1", "l2", "backup"}) || !strings.Contains(resp.Reply, "backup") {
		t.Fatalf("unrestricted: calls = %v, err = %v; want the reviewer step to fail over to backup", *calls, err)
	}

	a, calls = chainAgent(t, entries, chain)
	resp, err = runTurn(t, a, true, req)
	if err != nil || !slices.Equal(*calls, []string{"l1", "l2"}) || !strings.Contains(resp.Reply, "l1") {
		t.Fatalf("local-only: calls = %v, err = %v; want l1's reply kept and no backup", *calls, err)
	}
}
