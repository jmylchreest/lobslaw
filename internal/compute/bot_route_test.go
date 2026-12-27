package compute

import (
	"context"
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

func TestABotRunsOnTheChainItNames(t *testing.T) {
	t.Parallel()
	localOnly := config.ChainConfig{Label: "local-only", MinTrustTier: types.TrustLocal, Steps: []config.ChainStepConfig{{Provider: "big"}}}
	for _, tc := range []struct {
		name, chain, want string
	}{
		{name: "named chain", chain: "deep", want: "big"},
		{name: "no chain", want: "cheap"},
		{name: "unknown chain", chain: "gone", want: "cheap"},
		{name: "chain below its floor", chain: "local-only", want: "cheap"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// The judge would keep the turn on the primary; only the bot's choice moves it.
			a, calls := routedAgent(t, []config.ChainConfig{deepChainCfg(), localOnly}, `{"complexity": 5, "hint": "fast"}`)
			req := ProcessMessageRequest{Message: "hello", Bot: &BotProfile{ID: "house", ModelRole: tc.chain}}
			ctx := WithRoute(context.Background(), a.resolveRoute(context.Background(), req))
			if _, err := a.dispatchWithBackup(ctx, ChatRequest{}); err != nil {
				t.Fatal(err)
			}
			if len(*calls) == 0 || (*calls)[0] != tc.want {
				t.Errorf("calls = %v, want the turn to start at %s", *calls, tc.want)
			}
		})
	}
}

func TestAResumedBotTurnKeepsItsChain(t *testing.T) {
	t.Parallel()
	a, calls := routedAgent(t, []config.ChainConfig{deepChainCfg()}, "")
	budget, err := NewTurnBudget(BudgetCaps{})
	if err != nil {
		t.Fatal(err)
	}
	req := ProcessMessageRequest{Message: "hello", Budget: budget, Bot: &BotProfile{ID: "house", ModelRole: "deep"}}
	if _, err := a.ResumeFromConfirmation(context.Background(), req, []Message{{Role: "user", Content: "hello"}}); err != nil {
		t.Fatal(err)
	}
	if len(*calls) == 0 || (*calls)[0] != "big" {
		t.Errorf("calls = %v; the resumed turn left the bot's chain", *calls)
	}
}

// floorAgent has a local provider that fails over to backup, behind a chain that demands local trust.
func floorAgent(t *testing.T, backupTier types.TrustTier, steps []config.ChainStepConfig) (*Agent, *[]string) {
	t.Helper()
	calls := &[]string{}
	reg := NewProviderRegistry()
	reg.Register(ProviderEntry{Label: "home", TrustTier: types.TrustLocal, Client: &scriptedProvider{label: "home", calls: calls}})
	reg.Register(ProviderEntry{Label: "flaky", TrustTier: types.TrustLocal, Backup: "backup", Client: &scriptedProvider{label: "flaky", err: Transient(errors.New("down")), calls: calls}})
	reg.Register(ProviderEntry{Label: "backup", TrustTier: backupTier, Client: &scriptedProvider{label: "backup", calls: calls}})
	cfg := &config.ComputeConfig{
		Providers: []config.ProviderConfig{
			{Label: "home", Endpoint: "https://example.invalid", Model: "h", TrustTier: types.TrustLocal},
			{Label: "flaky", Endpoint: "https://example.invalid", Model: "f", TrustTier: types.TrustLocal},
			{Label: "backup", Endpoint: "https://example.invalid", Model: "b", TrustTier: backupTier},
		},
		Chains: []config.ChainConfig{{Label: "home-only", MinTrustTier: types.TrustLocal, Steps: steps}},
	}
	resolver, err := NewResolver(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &Agent{cfg: AgentConfig{
		Provider:     &scriptedProvider{label: "unused", calls: calls},
		Providers:    reg,
		PrimaryLabel: "home",
		Resolver:     resolver,
		MaxToolLoops: DefaultMaxToolLoops,
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	}}, calls
}

func TestABotChainKeepsItsFloorThroughFailover(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		tier types.TrustTier
		want bool
	}{{name: "backup below the chain floor", tier: types.TrustPublic}, {name: "backup at the chain floor", tier: types.TrustLocal, want: true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, calls := floorAgent(t, tc.tier, []config.ChainStepConfig{{Provider: "flaky"}})
			req := ProcessMessageRequest{Message: "hello", Bot: &BotProfile{ID: "house", ModelRole: "home-only"}}
			ctx := WithRoute(context.Background(), a.resolveRoute(context.Background(), req))
			_, err := a.dispatchWithBackup(ctx, ChatRequest{})
			if used := slices.Contains(*calls, "backup"); used != tc.want || (err == nil) != tc.want {
				t.Fatalf("calls = %v, err = %v; want backup used = %v", *calls, err, tc.want)
			}
		})
	}
}

func TestAChainStepKeepsTheChainFloorThroughFailover(t *testing.T) {
	t.Parallel()
	a, calls := floorAgent(t, types.TrustPublic, []config.ChainStepConfig{{Provider: "home"}, {Provider: "flaky", Role: "reviewer"}})
	budget, err := NewTurnBudget(BudgetCaps{})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := a.RunToolCallLoop(context.Background(), ProcessMessageRequest{Message: "hello", Budget: budget, Bot: &BotProfile{ID: "house", ModelRole: "home-only"}})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(*calls, "backup") || !strings.Contains(resp.Reply, "home") {
		t.Fatalf("calls = %v, reply = %q; the reviewer step failed over below the chain floor", *calls, resp.Reply)
	}
}

// localOnlyAgent wires a registry by hand: each test picks the tiers, chain and failing provider.
func localOnlyAgent(t *testing.T, entries ...localOnlyEntry) (*Agent, *[]string) {
	t.Helper()
	calls := &[]string{}
	reg := NewProviderRegistry()
	for _, e := range entries {
		reg.Register(ProviderEntry{
			Label:     e.label,
			TrustTier: e.tier,
			Backup:    e.backup,
			Client:    &scriptedProvider{label: e.label, err: e.err, calls: calls},
		})
	}
	return &Agent{cfg: AgentConfig{
		Provider:     &scriptedProvider{label: "unused", calls: calls},
		Providers:    reg,
		PrimaryLabel: entries[0].label,
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	}}, calls
}

type localOnlyEntry struct {
	label  string
	tier   types.TrustTier
	backup string
	err    error
}

func TestLocalOnlyRoutesOnlyToLocal(t *testing.T) {
	t.Parallel()
	// Public is first in the walk; under local-only it must give way to the local provider.
	a, calls := localOnlyAgent(t,
		localOnlyEntry{label: "pub", tier: types.TrustPublic, backup: "loc"},
		localOnlyEntry{label: "loc", tier: types.TrustLocal},
	)
	ctx := turn.WithRestrictions(context.Background(), &pb.WorkRestrictions{LocalOnly: true})
	if _, err := a.dispatchWithBackup(ctx, ChatRequest{}); err != nil {
		t.Fatalf("the local candidate should have served the turn: %v", err)
	}
	if !slices.Equal(*calls, []string{"loc"}) {
		t.Errorf("calls = %v, want only the local provider", *calls)
	}
}

func TestLocalOnlyNeverFailsOverToPublic(t *testing.T) {
	t.Parallel()
	// home and flaky (local) fail; local-only must not fail over to healthy public backup.
	a, calls := localOnlyAgent(t,
		localOnlyEntry{label: "home", tier: types.TrustLocal, backup: "flaky", err: Transient(errors.New("home down"))},
		localOnlyEntry{label: "flaky", tier: types.TrustLocal, backup: "backup", err: Transient(errors.New("flaky down"))},
		localOnlyEntry{label: "backup", tier: types.TrustPublic},
	)
	ctx := turn.WithRestrictions(context.Background(), &pb.WorkRestrictions{LocalOnly: true})
	_, err := a.dispatchWithBackup(ctx, ChatRequest{})
	if err == nil {
		t.Fatal("expected an error when every local provider fails under local-only")
	}
	if slices.Contains(*calls, "backup") {
		t.Errorf("backup (public) called despite local-only restriction; calls = %v", *calls)
	}
}

func TestLocalOnlyUnsetTierFailsClosed(t *testing.T) {
	t.Parallel()
	// An UNSET tier fails any floor: the turn must fail closed, not reach an undeclared provider.
	a, calls := localOnlyAgent(t,
		localOnlyEntry{label: "unset", tier: types.TrustUnset},
	)
	ctx := turn.WithRestrictions(context.Background(), &pb.WorkRestrictions{LocalOnly: true})
	_, err := a.dispatchWithBackup(ctx, ChatRequest{})
	var below *ErrBelowTrustFloor
	if !errors.As(err, &below) {
		t.Fatalf("expected ErrBelowTrustFloor for an unset tier under local-only, got %v", err)
	}
	if below.Floor != types.TrustLocal {
		t.Errorf("floor = %v, want TrustLocal", below.Floor)
	}
	if len(*calls) != 0 {
		t.Errorf("unset-tier provider was called: %v", *calls)
	}
}

func TestUnrestrictedRoutingUnchanged(t *testing.T) {
	t.Parallel()
	// Unrestricted, the walk fails over to public as before; the local-only twin pins the difference.
	a, calls := localOnlyAgent(t,
		localOnlyEntry{label: "home", tier: types.TrustLocal, backup: "backup", err: Transient(errors.New("home down"))},
		localOnlyEntry{label: "backup", tier: types.TrustPublic},
	)
	if _, err := a.dispatchWithBackup(context.Background(), ChatRequest{}); err != nil {
		t.Fatalf("unrestricted failover should succeed: %v", err)
	}
	if !slices.Equal(*calls, []string{"home", "backup"}) {
		t.Errorf("calls = %v, want [home backup]", *calls)
	}
}
