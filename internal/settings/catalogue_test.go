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
		if e, ok := Lookup(key); ok {
			t.Errorf("Lookup(%q) = %+v; want not-found", key, e)
		}
	}
	if e, ok := Lookup(KeyMaxToolCalls); !ok || e.Tier != Tier1 {
		t.Errorf("Lookup(%q) = %+v, %v; want tier 1", KeyMaxToolCalls, e, ok)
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

func TestCredentialBearingLocationsAreTreatedAsSecret(t *testing.T) {
	for _, key := range []string{"security.egress_upstream_proxy", "trace.otlp_endpoint", "compute.embeddings.endpoint", "memory.snapshot.target", "auth.jwks_url", "compute.fetch_antibot_url", "gateway.channels.bot_token"} {
		if !IsSecretKey(key) {
			t.Errorf("%q may embed credentials but is not treated as secret", key)
		}
	}
	for _, key := range []string{"compute.context.tail_tokens", "cluster.data_dir", "logging.level", "compute.max_recall"} {
		if IsSecretKey(key) {
			t.Errorf("%q is plain and must stay visible", key)
		}
	}
}

// reviewedStringLeaves are the string and list keys a human has read and judged to hold no credential; a writer sees their values.
var reviewedStringLeaves = []string{
	"audit.local.path",
	"auth.issuer",
	"cluster.advertise_addr",
	"cluster.data_dir",
	"cluster.listen_addr",
	"cluster.mtls.ca_cert",
	"cluster.mtls.enrol_addr",
	"cluster.mtls.node_cert",
	"cluster.mtls.operator_ca_cert",
	"compute.approval_mode",
	"compute.artifact_mount",
	"compute.audio.provider",
	"compute.builtin_hot_tools",
	"compute.context.compact_instructions",
	"compute.default_chain",
	"compute.disabled_tools",
	"compute.embeddings.format",
	"compute.embeddings.model",
	"compute.embeddings.passage_prefix",
	"compute.embeddings.query_prefix",
	"compute.embeddings.type",
	"compute.fetch_user_agent",
	"compute.image.provider",
	"compute.pdf.provider",
	"compute.roles.command_risk.provider",
	"compute.roles.main.provider",
	"compute.roles.preflight.provider",
	"compute.roles.review.provider",
	"compute.roles.summariser.provider",
	"compute.shell_approval.scratch_paths",
	"compute.shell_approval.verdict_trust",
	"compute.speak.provider",
	"compute.video.provider",
	"compute.vision.provider",
	"compute.web_search.provider",
	"compute.web_search.providers",
	"debug.pprof_addr",
	"debug.profile_capture.dir",
	"discovery.broadcast_address",
	"discovery.seed_nodes",
	"gateway.default_timezone",
	"gateway.incoming_dir",
	"gateway.queue_mode",
	"gateway.anonymous_rest_scope",
	"gateway.unknown_user_scope",
	"logging.format",
	"logging.level",
	"memory.dream.schedule",
	"memory.session.schedule",
	"memory.snapshot.recipients",
	"notify.channels",
	"notify.subjects",
	"sandbox.policy_dirs",
	"sandbox.require",
	"security.binary_install_prefix",
	"security.clawhub_binary_hosts",
	"security.clawhub_install_mount",
	"security.egress_allow_ranges",
	"security.egress_uds_path",
	"security.fetch_url_allow_hosts",
	"security.github.client_id",
	"security.github.exclude",
	"security.github.include",
	"self_learning.mode",
	"self_learning.notify.channels",
	"self_learning.notify.subjects",
	"skills.dev_source",
	"skills.signing_policy",
	"skills.storage_label",
	"skills.trusted_publishers",
	"soul.path",
	"trace.dir",
	"trace.service_name",
	"ui-web.backend",
	"ui-web.hearth_monitor_form_reads",
	"ui-web.hearth_monitor_form_writes",
	"ui-web.hearth_monitor_hosts",
}

func isTextual(l Leaf) bool {
	k := kindOf(l.Type)
	return k == "string" || k == "list"
}

func TestEveryTextLeafIsEitherSecretOrReviewed(t *testing.T) {
	reviewed := map[string]bool{}
	for _, k := range reviewedStringLeaves {
		reviewed[k] = true
	}
	for _, l := range Leaves() {
		if isTextual(l) && !l.Secret && !reviewed[l.Key] {
			t.Errorf("%s is a new string or list setting that IsSecretKey does not catch: decide whether it can hold a credential, then hide it in IsSecretKey or add it to reviewedStringLeaves", l.Key)
		}
	}
	leaves := leafKeys()
	for k := range reviewed {
		l, ok := leaves[k]
		switch {
		case !ok:
			t.Errorf("reviewedStringLeaves names %s, which is no longer a config key", k)
		case l.Secret:
			t.Errorf("reviewedStringLeaves names %s, which IsSecretKey now hides", k)
		case !isTextual(l):
			t.Errorf("reviewedStringLeaves names %s, which is not a string or list", k)
		}
	}
}
