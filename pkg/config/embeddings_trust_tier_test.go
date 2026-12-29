package config

import (
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

// The embeddings tier gates local-only embedding: an unset tier stays
// legal (backward compat — a hosted endpoint simply refuses local-only
// turns at call time), but an out-of-range number must fail at load.
// The range check lives in the loader for the same reason the
// providers' has: a bare TOML integer never reaches the type's
// UnmarshalText, mapstructure converts it straight through.
func TestValidateEmbeddingsTrustTierAcceptsUnsetAndValid(t *testing.T) {
	t.Parallel()
	for _, tier := range []types.TrustTier{types.TrustUnset, types.TrustPublic, types.TrustPrivate, types.TrustLocal} {
		if err := validateEmbeddingsTrustTier(EmbeddingsConfig{TrustTier: tier}); err != nil {
			t.Errorf("tier %d: %v; want accepted", int(tier), err)
		}
	}
}

func TestValidateEmbeddingsTrustTierRejectsOutOfRange(t *testing.T) {
	t.Parallel()
	for _, tier := range []types.TrustTier{types.TrustTier(-1), types.TrustTier(500)} {
		err := validateEmbeddingsTrustTier(EmbeddingsConfig{TrustTier: tier})
		if err == nil {
			t.Errorf("tier %d accepted; want out-of-range rejection", int(tier))
			continue
		}
		if !strings.Contains(err.Error(), "compute.embeddings") {
			t.Errorf("tier %d: err = %q; wants the block named", int(tier), err)
		}
		if !strings.Contains(err.Error(), "higher is more trusted") {
			t.Errorf("tier %d: err = %q; wants the scale direction stated", int(tier), err)
		}
	}
}

// End-to-end through Load: the name must decode, and a bare
// out-of-range integer must fail — the same failure mode provider
// tiers have (a bare integer skips UnmarshalText entirely).
func TestTOMLEmbeddingsTrustTierLoadsAndValidates(t *testing.T) {
	t.Parallel()
	path := writeTOML(t, `
[compute.embeddings]
type        = "remote"
endpoint    = "https://example.invalid/v1/embeddings"
model       = "m"
dims        = 2
trust_tier  = "local"
`)
	cfg, err := Load(LoadOptions{Path: path, SkipEnv: true})
	if err != nil {
		t.Fatalf("a local embeddings tier should load: %v", err)
	}
	if got := cfg.Compute.Embeddings.TrustTier; got != types.TrustLocal {
		t.Errorf("tier = %d, want TrustLocal (%d)", int(got), int(types.TrustLocal))
	}

	path = writeTOML(t, `
[compute.embeddings]
type        = "remote"
endpoint    = "https://example.invalid/v1/embeddings"
model       = "m"
dims        = 2
trust_tier  = 500
`)
	_, err = Load(LoadOptions{Path: path, SkipEnv: true})
	if err == nil {
		t.Fatal("an out-of-range embeddings trust_tier loaded")
	}
	if !strings.Contains(err.Error(), "higher is more trusted") {
		t.Errorf("err = %q; it does not say which direction the scale runs", err)
	}
}
