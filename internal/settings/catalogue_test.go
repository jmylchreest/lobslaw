package settings

import (
	"errors"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/pkg/config"
)

func leafKeys() map[string]Leaf {
	out := map[string]Leaf{}
	for _, l := range Leaves() {
		out[l.Key] = l
	}
	return out
}

func TestEveryCatalogueEntryNamesARealNonSecretKey(t *testing.T) {
	leaves := leafKeys()
	for _, e := range Entries() {
		leaf, ok := leaves[e.Key]
		if !ok {
			t.Errorf("catalogue key %q is not a config.Config leaf", e.Key)
			continue
		}
		if leaf.Secret || IsSecretKey(e.Key) {
			t.Errorf("catalogue key %q looks like a secret", e.Key)
		}
		if e.Tier == Tier1 && (e.apply == nil || e.fileValue == nil || e.Min >= e.Max) {
			t.Errorf("tier 1 key %q lacks a setter, a file reader or sane bounds", e.Key)
		}
		if e.Tier == Tier1 && (e.Default < e.Min || e.Default > e.Max) {
			t.Errorf("tier 1 key %q has a default outside its bounds", e.Key)
		}
	}
}

func TestLeavesCoverKnownKeysAndFlagSecrets(t *testing.T) {
	leaves := leafKeys()
	for _, key := range []string{"compute.limits.max_tool_calls_per_turn", "compute.context.tail_tokens", "compute.max_recall"} {
		if _, ok := leaves[key]; !ok {
			t.Errorf("missing leaf %q", key)
		}
	}
	if len(leaves) < 100 {
		t.Fatalf("only %d leaves found; the walk is not reaching nested structs", len(leaves))
	}
	for _, key := range []string{"auth.jwt_secret_ref", "memory.encryption.key_ref"} {
		if l, ok := leaves[key]; !ok || !l.Secret {
			t.Errorf("%q must exist and be flagged secret", key)
		}
	}
	for _, key := range []string{"compute.context.tail_tokens", "compute.max_recall_tokens"} {
		if leaves[key].Secret {
			t.Errorf("%q is a count of tokens, not a secret", key)
		}
	}
}

func TestEveryReferenceLeafIsSecret(t *testing.T) {
	for _, l := range Leaves() {
		if len(l.Key) > 4 && l.Key[len(l.Key)-4:] == "_ref" && !l.Secret {
			t.Errorf("%q ends in _ref but is not flagged secret", l.Key)
		}
	}
}

func TestUnlistedKeysAreTier3(t *testing.T) {
	for _, key := range []string{"gateway.channels", "cluster.data_dir", "no.such.key", "memory.encryption.key_ref"} {
		if got := TierOf(key); got != Tier3 {
			t.Errorf("TierOf(%q) = %d, want 3", key, got)
		}
	}
	if got := TierOf(KeyMaxToolCalls); got != Tier1 {
		t.Errorf("TierOf(%q) = %d, want 1", KeyMaxToolCalls, got)
	}
}

func TestRenderTOML(t *testing.T) {
	for _, tc := range []struct {
		name  string
		key   string
		value any
		want  string
	}{
		{"nested int", KeyMaxToolCalls, 30, "[compute.limits]\nmax_tool_calls_per_turn = 30\n"},
		{"top level table", "compute.max_recall", 4, "[compute]\nmax_recall = 4\n"},
		{"string", "cluster.data_dir", "/var/lib/lobslaw", "[cluster]\ndata_dir = \"/var/lib/lobslaw\"\n"},
		{"string list", "gateway.egress.allow", []string{"a.example", "b.example"}, "[gateway.egress]\nallow = [\"a.example\", \"b.example\"]\n"},
		{"duration", "gateway.rest.idle_timeout", 90 * time.Second, "[gateway.rest]\nidle_timeout = \"1m30s\"\n"},
		{"hyphenated table", "compute-teams.enabled", true, "[compute-teams]\nenabled = true\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := RenderTOML(tc.key, tc.value)
			if err != nil || got != tc.want {
				t.Fatalf("RenderTOML = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestValidateBounds(t *testing.T) {
	summary := 500
	withSummary := &config.ComputeConfig{Context: config.ContextConfig{CompactMaxSummaryTokens: &summary}}
	for _, tc := range []struct {
		key string
		v   int64
		cfg *config.ComputeConfig
		ok  bool
	}{
		{KeyMaxToolCalls, 1, &config.ComputeConfig{}, true},
		{KeyMaxToolCalls, 500, &config.ComputeConfig{}, true},
		{KeyMaxToolCalls, 0, &config.ComputeConfig{}, false},
		{KeyMaxToolCalls, 501, &config.ComputeConfig{}, false},
		{KeyTailTokens, 4000, withSummary, true},
		{KeyTailTokens, 500, withSummary, false},
		{KeyTailTokens, 0, &config.ComputeConfig{}, false},
		{KeyTailTokens, 1_000_001, &config.ComputeConfig{}, false},
		{KeyMaxRecall, 50, &config.ComputeConfig{}, true},
		{KeyMaxRecall, 51, &config.ComputeConfig{}, false},
		{KeyMaxRecallTokens, 20_000, &config.ComputeConfig{}, true},
		{KeyMaxRecallTokens, -1, &config.ComputeConfig{}, false},
	} {
		e, _ := Lookup(tc.key)
		err := e.Validate(tc.v, tc.cfg)
		if (err == nil) != tc.ok || (err != nil && !errors.Is(err, ErrOutOfBounds)) {
			t.Errorf("Validate(%s, %d) = %v, want ok=%v", tc.key, tc.v, err, tc.ok)
		}
	}
}

func TestFileValueFollowsTheFileThenTheDefault(t *testing.T) {
	tail := 1234
	explicit := &config.ComputeConfig{
		Limits:          config.LimitsConfig{MaxToolCallsPerTurn: 12},
		Context:         config.ContextConfig{TailTokens: &tail},
		MaxRecall:       5,
		MaxRecallTokens: 900,
	}
	for key, want := range map[string]int64{KeyMaxToolCalls: 12, KeyTailTokens: 1234, KeyMaxRecall: 5, KeyMaxRecallTokens: 900} {
		e, _ := Lookup(key)
		if got := e.FileValue(explicit); got != want {
			t.Errorf("%s file value = %d, want %d", key, got, want)
		}
	}
	for key, want := range map[string]int64{KeyTailTokens: compute.DefaultTailTokens, KeyMaxRecall: compute.DefaultMaxRecall, KeyMaxRecallTokens: compute.DefaultMaxRecallTokens} {
		e, _ := Lookup(key)
		if got := e.FileValue(&config.ComputeConfig{}); got != want || e.Default != want {
			t.Errorf("%s unset file value = %d (default %d), want %d", key, got, e.Default, want)
		}
	}
}

// With neither [compute.limits] nor [compute.budgets] set, FromComputeConfig yields no cap at all, not the documented 30.
func TestToolCallFileValueIsTheEffectiveCapNotTheDocumentedDefault(t *testing.T) {
	e, _ := Lookup(KeyMaxToolCalls)
	if got := e.FileValue(&config.ComputeConfig{}); got != 0 {
		t.Fatalf("unset file value = %d, want 0 (unlimited, as FromComputeConfig yields)", got)
	}
	bridged := &config.ComputeConfig{Budgets: config.BudgetsConfig{MaxToolCallsPerTurn: 9}}
	if got := e.FileValue(bridged); got != 9 {
		t.Fatalf("deprecated [compute.budgets] value = %d, want 9", got)
	}
}
