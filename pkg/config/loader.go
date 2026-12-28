package config

import (
	"errors"
	"fmt"
	"net"
	"net/mail"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/go-viper/mapstructure/v2"
	koanftoml "github.com/knadh/koanf/parsers/toml/v2"
	koanfenv "github.com/knadh/koanf/providers/env/v2"
	koanffile "github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

const (
	envPrefix     = "LOBSLAW__" // prefix + section separator collapsed; no trailing-underscore pitfall
	keyDelim      = "."
	envSectionSep = "__" // double underscore separates sections; single stays inside a key name
)

// LoadOptions controls how Load resolves its config source.
type LoadOptions struct {
	Path    string // explicit path; wins over all other sources
	SkipEnv bool   // disable env-var overrides (tests)
}

// Load reads lobslaw configuration in priority order (highest wins):
// opts.Path, $LOBSLAW_CONFIG, ./config.toml, $XDG_CONFIG_HOME/lobslaw/config.toml,
// $HOME/.config/lobslaw/config.toml. Missing file is OK — env-only is valid.
//
// System-wide paths like /etc/lobslaw/ are deliberately NOT in the
// fallback chain: lobslaw is container-first, and in containers the
// config root is the working directory or a mounted volume, not /etc.
// Dev workflows use the CWD-relative or XDG paths.
//
// Env-var overrides use double underscore (__) as the section
// separator and preserve single underscores inside keys:
//
//	LOBSLAW__MEMORY__RAFT_PORT=9999          → memory.raft_port
//	LOBSLAW__MEMORY__ENCRYPTION__KEY_REF=... → memory.encryption.key_ref
//
// The prefix is lowercased and stripped; what remains is split on
// __ into a hierarchy path. Top-level section hyphens can be written as
// underscores (UI_WEB maps to ui-web); nested key underscores are preserved.
func Load(opts LoadOptions) (*Config, error) {
	k := koanf.New(keyDelim)

	path, err := findConfigPath(opts.Path)
	if err != nil {
		return nil, err
	}
	if path != "" {
		if err := k.Load(koanffile.Provider(path), koanftoml.Parser()); err != nil {
			return nil, fmt.Errorf("%w: read %s: %w", types.ErrInvalidConfig, path, err)
		}
	}

	if !opts.SkipEnv {
		sections := envSectionNames()
		sources := make(map[string]string)
		var collision error
		if err := k.Load(koanfenv.Provider(".", koanfenv.Opt{
			Prefix: envPrefix,
			TransformFunc: func(key, value string) (string, any) {
				source := key
				key = strings.ToLower(strings.TrimPrefix(key, envPrefix))
				section, rest, nested := strings.Cut(key, envSectionSep)
				if canonical, ok := sections[section]; ok {
					section = canonical
				}
				key = section
				if nested {
					key += keyDelim + strings.ReplaceAll(rest, envSectionSep, keyDelim)
				}
				if previous, ok := sources[key]; ok && previous != source {
					collision = fmt.Errorf("%w: environment variables %s and %s both set %s", types.ErrInvalidConfig, previous, source, key)
				}
				sources[key] = source
				return key, value
			},
		}), nil); err != nil {
			return nil, fmt.Errorf("%w: env overlay: %w", types.ErrInvalidConfig, err)
		}
		if collision != nil {
			return nil, collision
		}
	}

	cfg := &Config{}
	if err := k.UnmarshalWithConf("", cfg, koanf.UnmarshalConf{
		Tag:           "koanf",
		DecoderConfig: decoderConfig(),
	}); err != nil {
		return nil, fmt.Errorf("%w: unmarshal: %w", types.ErrInvalidConfig, err)
	}
	cfg.resolvedPath = path

	// LOBSLAW_PROVIDER_<LABEL>_<FIELD> env vars merge with the TOML-
	// sourced providers slice before validation, so operators can
	// declare providers entirely via env (container-first workflow)
	// or override individual fields on a TOML-declared provider.
	if !opts.SkipEnv {
		if err := applyEnvProviders(cfg); err != nil {
			return nil, fmt.Errorf("%w: env providers: %w", types.ErrInvalidConfig, err)
		}
	}

	if cfg.Security.BinaryInstallPrefix == "" {
		cfg.Security.BinaryInstallPrefix = DefaultBinaryInstallPrefix
	}
	cfg.ComputeTeams = cfg.ComputeTeams.WithDefaults()

	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// envSectionNames derives shell-friendly section names from the config schema.
// Only section hyphens become underscores; nested keys such as public_url and
// existing underscore sections such as self_learning retain their spelling.
func envSectionNames() map[string]string {
	sections := make(map[string]string)
	schema := reflect.TypeFor[Config]()
	for field := range schema.Fields() {
		name, _, _ := strings.Cut(field.Tag.Get("koanf"), ",")
		if name != "" && name != "-" {
			sections[strings.ReplaceAll(name, "-", "_")] = name
		}
	}
	return sections
}

// Validate checks required-key invariants that cross subsystem
// boundaries and must hold before any node starts. Subsystem-
// specific invariants (e.g. cert file existence, provider label
// uniqueness) are validated by their owning packages.
func (c *Config) Validate() error {
	if err := c.ComputeTeams.Validate(); err != nil {
		return err
	}
	if c.Policy.RulesRevision < 0 {
		return fmt.Errorf("%w: policy.rules_revision must be >= 0", types.ErrInvalidConfig)
	}
	if c.Memory.Enabled && c.Memory.Encryption.KeyRef == "" {
		return fmt.Errorf("%w: memory.enabled=true requires memory.encryption.key_ref (e.g. env:LOBSLAW_MEMORY_KEY)", types.ErrInvalidConfig)
	}
	if c.Memory.Enabled && !c.Storage.Enabled {
		return fmt.Errorf("%w: memory.enabled=true requires storage.enabled=true on the same node (snapshot-export targets resolve via local storage mounts)", types.ErrInvalidConfig)
	}
	if err := c.Memory.Snapshot.Validate(); err != nil {
		return err
	}
	if err := validateProviderBackups(c.Compute.Providers); err != nil {
		return err
	}
	if err := validateProviderLimits(c.Compute.Providers); err != nil {
		return err
	}
	if err := validateTrustTiers(c.Compute.Providers); err != nil {
		return err
	}
	if err := validateEmbeddingsTrustTier(c.Compute.Embeddings); err != nil {
		return err
	}
	if err := validateContextConfig(c.Compute.Context); err != nil {
		return err
	}
	if err := validateSearchProviders(c.Compute); err != nil {
		return err
	}
	if err := validateChainTriggers(c.Compute); err != nil {
		return err
	}
	if err := validateSecretProviders(c.Secrets); err != nil {
		return err
	}
	if err := validateAnonymousReserved(c.Users, c.Identity.Aliases); err != nil {
		return err
	}
	if err := ValidateGatewayServices(c.Gateway.Services); err != nil {
		return err
	}
	if err := validateQueueMode(c.Gateway.QueueMode); err != nil {
		return err
	}
	if err := validateUIWebAuth(c.UIWeb, c.Auth); err != nil {
		return err
	}
	if err := ValidateConsolePublicURL(c.UIWeb.PublicURL); err != nil {
		return err
	}
	if err := c.Security.GitHub.Validate(); err != nil {
		return err
	}
	if err := c.MCP.Validate(); err != nil {
		return err
	}
	if err := validateProfileCapture(c.Debug.ProfileCapture); err != nil {
		return err
	}
	if err := validateSandboxRequire(c.Sandbox.Require); err != nil {
		return err
	}
	return validateGatewayChannels(c)
}

// validateGatewayChannels checks [[gateway.channels]] entries against each other and their type.
func validateGatewayChannels(c *Config) error {
	signals, emails := 0, 0
	for _, ch := range c.Gateway.Channels {
		// One bot number, one signal-cli: `lobslaw signal link` and the
		// node must agree on which entry, data directory and account.
		if ch.Type == "signal" {
			if signals++; signals > 1 {
				return fmt.Errorf("%w: only one [[gateway.channels]] entry may have type = \"signal\"", types.ErrInvalidConfig)
			}
		}
		if ch.Type == "email" {
			if emails++; emails > 1 {
				return fmt.Errorf("%w: only one [[gateway.channels]] entry may have type = \"email\"", types.ErrInvalidConfig)
			}
			if err := validateEmailChannel(ch); err != nil {
				return err
			}
		}
		if ch.NotifyTasks && (ch.Type != "telegram" || c.UIWeb.PublicURL == "") {
			return fmt.Errorf("%w: notify_tasks requires a Telegram channel and [ui-web].public_url", types.ErrInvalidConfig)
		}
		if ch.Ingest != nil && ch.Type != "webhook" {
			return fmt.Errorf("%w: ingest is only supported on webhook channels", types.ErrInvalidConfig)
		}
	}
	return nil
}

// validateEmailChannel checks an email channel's addresses, credentials and sender checks.
func validateEmailChannel(ch GatewayChannelConfig) error {
	if _, err := mail.ParseAddress(ch.Address); err != nil || !strings.Contains(ch.Address, "@") {
		return fmt.Errorf("%w: email channel: address %q is not an email address", types.ErrInvalidConfig, ch.Address)
	}
	for key, addr := range map[string]string{"imap_addr": ch.IMAPAddr, "smtp_addr": ch.SMTPAddr} {
		if host, port, err := net.SplitHostPort(addr); err != nil || host == "" || port == "" {
			return fmt.Errorf("%w: email channel: %s %q must be host:port", types.ErrInvalidConfig, key, addr)
		}
	}
	if strings.TrimSpace(ch.PasswordRef) == "" {
		return fmt.Errorf("%w: email channel: password_ref is required", types.ErrInvalidConfig)
	}
	if len(ch.TrustedAuthservIDs) == 0 {
		return fmt.Errorf("%w: email channel: trusted_authserv_ids is required; it names the receiving server whose SPF and DKIM results are believed", types.ErrInvalidConfig)
	}
	if ch.PollInterval < 0 {
		return fmt.Errorf("%w: email channel: poll_interval must not be negative", types.ErrInvalidConfig)
	}
	for sender := range ch.UserScopes {
		if _, err := mail.ParseAddress(sender); err != nil {
			return fmt.Errorf("%w: email channel: user_scopes key %q is not an email address", types.ErrInvalidConfig, sender)
		}
	}
	return nil
}

// ValidateSelectedFunctions checks security requirements after CLI flags and
// configuration have been resolved into the effective node functions.
func (c *Config) ValidateSelectedFunctions(functions []types.NodeFunction) error {
	ui := c.UIWeb
	ui.Enabled = ui.Enabled || slices.Contains(functions, types.FunctionUIWeb)
	return validateUIWebAuth(ui, c.Auth)
}

// validateAnonymousReserved reserves the anonymous caller identity for the gateway.
func validateAnonymousReserved(users []UserConfig, aliases map[string]string) error {
	for _, u := range users {
		if strings.TrimSpace(u.ID) == types.AnonymousUserID {
			return fmt.Errorf("%w: [[user]] id %q is reserved for unauthenticated requests", types.ErrInvalidConfig, u.ID)
		}
	}
	for from, to := range aliases {
		if strings.TrimSpace(to) == types.AnonymousUserID {
			return fmt.Errorf("%w: [identity.aliases] %q maps to %q, which is reserved for unauthenticated requests", types.ErrInvalidConfig, from, to)
		}
	}
	return nil
}

// validateUIWebAuth refuses an unauthenticated console. The node's
// REST bind is host-empty (`:port`), which is every interface, so
// loopback exemption lives at the listener rather than here.
func validateUIWebAuth(ui UIWebConfig, auth AuthConfig) error {
	if !ui.Enabled || auth.RequireAuth {
		return nil
	}
	return fmt.Errorf("%w: [ui-web] enabled needs [auth] require_auth = true — "+
		"the console must not be reachable without a token. Bind to localhost and leave this off only if the listener is loopback-only",
		types.ErrInvalidConfig)
}

// validateProfileCapture checks the resolved values, so a lone every = "20s" meets the default duration.
func validateProfileCapture(p ProfileCaptureConfig) error {
	if p.Dir == "" {
		return nil
	}
	p = p.WithDefaults()
	switch {
	case !filepath.IsAbs(p.Dir):
		return fmt.Errorf("%w: [debug.profile_capture] dir %q must be absolute", types.ErrInvalidConfig, p.Dir)
	case p.Duration <= 0 || p.Duration >= p.Every:
		return fmt.Errorf("%w: [debug.profile_capture] duration %s must be positive and shorter than every %s",
			types.ErrInvalidConfig, p.Duration, p.Every)
	case p.Keep < 1:
		return fmt.Errorf("%w: [debug.profile_capture] keep %d must be at least 1", types.ErrInvalidConfig, p.Keep)
	}
	return nil
}

// validateTrustTiers rejects an out-of-range numeric trust_tier.
//
// Needed because a BARE TOML integer never reaches the type's own
// UnmarshalText: mapstructure converts int to int directly, so only
// the quoted and named forms get validated on the way in. An operator
// writing `trust_tier = 500` would otherwise load a value that fails
// every comparison, and find out later through an error about
// something else.
//
// Zero is refused with its own message. It is the value an omitted
// field takes, so somebody who wrote it explicitly meant a tier and
// got "unset" — and "0 is not a tier" is a far better thing to read
// than silence.
// validateProviderLimits rejects negative per-provider limits.
func validateProviderLimits(providers []ProviderConfig) error {
	for _, p := range providers {
		if p.MaxConcurrent < 0 {
			return fmt.Errorf("%w: provider %q: max_concurrent must not be negative", types.ErrInvalidConfig, p.Label)
		}
		if p.ContextTokens < 0 {
			return fmt.Errorf("%w: provider %q: context_tokens must not be negative", types.ErrInvalidConfig, p.Label)
		}
	}
	return nil
}

func validateTrustTiers(providers []ProviderConfig) error {
	for _, p := range providers {
		if p.TrustTier == types.TrustUnset {
			// Genuinely absent is fine: it only has to be declared once
			// a floor exists, and that is soul's check to make.
			continue
		}
		if !p.TrustTier.IsValid() {
			return fmt.Errorf(
				"%w: provider %q has trust_tier %d, which is out of range; use 1..%d "+
					"or a name (public, private, local), where higher is more trusted",
				types.ErrInvalidConfig, p.Label, int(p.TrustTier), int(types.MaxTrustTier))
		}
	}
	return nil
}

func validateEmbeddingsTrustTier(e EmbeddingsConfig) error {
	if e.TrustTier == types.TrustUnset {
		return nil
	}
	if !e.TrustTier.IsValid() {
		return fmt.Errorf(
			"%w: compute.embeddings has trust_tier %d, which is out of range; use 1..%d "+
				"or a name (public, private, local), where higher is more trusted",
			types.ErrInvalidConfig, int(e.TrustTier), int(types.MaxTrustTier))
	}
	return nil
}

// validateSearchProviders rejects the search config that would
// otherwise go wrong quietly.
//
// Which driver names exist is deliberately NOT checked here: the
// registry lives in internal/compute, above this package, and it
// already produces a better error than a duplicated list could
// ("unknown search driver %q; available: ..."). This checks only what
// config alone can know.
func validateSearchProviders(c ComputeConfig) error {
	seen := make(map[string]struct{}, len(c.SearchProviders))
	for _, p := range c.SearchProviders {
		if p.Label == "" {
			return fmt.Errorf("%w: every compute.search_providers entry needs a label", types.ErrInvalidConfig)
		}
		if _, dup := seen[p.Label]; dup {
			return fmt.Errorf("%w: duplicate compute.search_providers label %q", types.ErrInvalidConfig, p.Label)
		}
		seen[p.Label] = struct{}{}
		if p.TrustTier != types.TrustUnset && !p.TrustTier.IsValid() {
			return fmt.Errorf(
				"%w: search provider %q has trust_tier %d, which is out of range; use 1..%d "+
					"or a name (public, private, local), where higher is more trusted",
				types.ErrInvalidConfig, p.Label, int(p.TrustTier), int(types.MaxTrustTier))
		}
	}

	// Several backends declared and none chosen is ambiguous, and the
	// two ways of guessing — first declared, or all of them as a chain
	// — are both defensible, which is the tell that the operator
	// should say. A single declared backend needs no such statement.
	if len(c.SearchProviders) > 1 && len(c.WebSearch.Providers) == 0 && c.WebSearch.Provider == "" {
		return fmt.Errorf(
			"%w: %d search providers declared but compute.web_search selects none; "+
				"set providers = [\"label\", ...] in preference order (a chain fails over in the order given)",
			types.ErrInvalidConfig, len(c.SearchProviders))
	}
	if len(c.WebSearch.Providers) > 0 && c.WebSearch.Provider != "" {
		return fmt.Errorf("%w: compute.web_search sets both provider and providers; providers alone expresses either case",
			types.ErrInvalidConfig)
	}
	return nil
}

// reservedSecretSchemes are the two references that resolve against
// this machine and must not be shadowed by a provider.
//
// Duplicated here rather than imported from internal/secrets because
// pkg/config sits below internal and must not depend on it — the same
// reason validateQueueMode duplicates the gateway's mode names. The
// agreement is asserted from internal/secrets, which CAN see this
// package.
var reservedSecretSchemes = []string{"env", "file"}

// ReservedSecretSchemes exposes that list so internal/secrets can
// assert the two agree rather than hope they do — the same move
// internal/gateway makes for the queue-mode names.
func ReservedSecretSchemes() []string {
	return append([]string(nil), reservedSecretSchemes...)
}

// validateSecretProviders rejects secret config that would otherwise
// fail confusingly at first use.
//
// Which driver names exist is deliberately NOT checked: the registry
// lives in internal/secrets, above this package, and it already
// produces a better message than a duplicated list could.
func validateSecretProviders(c SecretsConfig) error {
	seen := make(map[string]struct{}, len(c.Providers))
	for _, p := range c.Providers {
		label := strings.ToLower(strings.TrimSpace(p.Label))
		if label == "" {
			return fmt.Errorf("%w: every [[secrets.providers]] entry needs a label; "+
				"the label is the reference scheme, so a provider labelled \"bw\" makes \"bw:app/key\" resolvable",
				types.ErrInvalidConfig)
		}
		for _, r := range reservedSecretSchemes {
			if label == r {
				return fmt.Errorf(
					"%w: [[secrets.providers]] label %q is reserved; %s: resolves against this machine "+
						"before any provider exists, and shadowing it would make the bootstrap path "+
						"depend on the thing it bootstraps",
					types.ErrInvalidConfig, p.Label, r)
			}
		}
		if _, dup := seen[label]; dup {
			return fmt.Errorf("%w: duplicate [[secrets.providers]] label %q; "+
				"a reference scheme can only mean one backend", types.ErrInvalidConfig, p.Label)
		}
		seen[label] = struct{}{}

		if strings.TrimSpace(p.Driver) == "" {
			return fmt.Errorf("%w: [[secrets.providers]] %q needs a driver (exec, bitwarden or onepassword)",
				types.ErrInvalidConfig, p.Label)
		}
		for _, arg := range p.Command {
			if strings.TrimSpace(arg) == "" {
				return fmt.Errorf("%w: [[secrets.providers]] %q has an empty element in command; "+
					"an empty argument is passed to the process and is almost never meant",
					types.ErrInvalidConfig, p.Label)
			}
		}
		if p.Timeout < 0 {
			return fmt.Errorf("%w: [[secrets.providers]] %q has a negative timeout",
				types.ErrInvalidConfig, p.Label)
		}
		// env used to BE the reference field, and a config written
		// against that version would now hand its CLI the literal
		// string "env:BW_SESSION" as a session token — authentication
		// failing for a reason nothing in the error would name.
		//
		// A silent semantics change is the worst kind, so a value that
		// still looks like a reference is a boot error naming the field
		// that replaced it. A plaintext value legitimately beginning
		// "env:" or "file:" is not a thing anyone has.
		for k, v := range p.Env {
			for _, scheme := range reservedSecretSchemes {
				if strings.HasPrefix(strings.TrimSpace(v), scheme+":") {
					return fmt.Errorf(
						"%w: [[secrets.providers]] %q sets env.%s to %q, which is a secret reference — "+
							"env is plaintext, so move it to [secrets.providers.secret_env] "+
							"(env holds non-secret settings like a config directory or CA path)",
						types.ErrInvalidConfig, p.Label, k, v)
				}
			}
		}
	}
	return nil
}

// domainTagMaxLen bounds a trigger.domains entry. A tag becomes one
// word in the judge's prompt and then a routing key, and something
// long enough to need a limit is not a subject tag any more, it is a
// paragraph pasted into the wrong field. 64 is generous for anything
// resembling a real one ("passenger-injury-litigation" is 28) while
// still catching that mistake.
const domainTagMaxLen = 64

// validateChainTriggers rejects a trigger.domains entry that would
// misbehave once it reaches the judge's prompt or the routing key:
// blank (declares nothing), a comma (the prompt joins the vocabulary
// with ", ", so a comma inside one entry reads back as two tags
// neither of which is what was declared), a newline, tab or carriage
// return (lands verbatim inside what is meant to be a single-line
// instruction), or excessive length (a paragraph, not a tag, by that
// point).
//
// The domains in force are the union of every trigger's, and that union
// is the list the preflight is told to choose from, so a bad entry is
// not merely ignored: it narrows the rule, or corrupts what the judge
// is asked to choose from. On a trigger that also sets min_complexity a
// blank entry changes the rule from "this complexity AND this subject"
// to complexity alone, which is a chain firing on turns the operator
// excluded.
//
// Case and surrounding space are NOT rejected: both sides normalise, so
// "Legal" and " legal " are the tag they look like.
func validateChainTriggers(c ComputeConfig) error {
	for _, ch := range c.Chains {
		for _, d := range ch.Trigger.Domains {
			if strings.TrimSpace(d) == "" {
				return fmt.Errorf("%w: chain %q has an empty entry in trigger.domains; "+
					"a domain is a subject tag the preflight is offered and a chain routes on, "+
					"so an empty one narrows the rule instead of widening it",
					types.ErrInvalidConfig, ch.Label)
			}
			if strings.Contains(d, ",") {
				return fmt.Errorf("%w: chain %q has a comma in trigger.domains entry %q; "+
					"a domain is a subject tag the preflight is offered and a chain routes on, "+
					"and the prompt joins the vocabulary with commas, so this one entry would "+
					"read back as two tags, neither of which is what was declared",
					types.ErrInvalidConfig, ch.Label, d)
			}
			if hasDisallowedWhitespace(d) {
				return fmt.Errorf("%w: chain %q has a newline, tab or carriage return in "+
					"trigger.domains entry %q; a domain is a subject tag the preflight is "+
					"offered and a chain routes on, and this one would land verbatim in the "+
					"judge's system prompt instead of staying a single tag",
					types.ErrInvalidConfig, ch.Label, d)
			}
			// Runes, not bytes: this bound exists to catch a paragraph
			// in the wrong field, and counting bytes would refuse a
			// short tag written in a non-Latin script.
			if utf8.RuneCountInString(d) > domainTagMaxLen {
				return fmt.Errorf("%w: chain %q has a trigger.domains entry over %d characters; "+
					"a domain is a subject tag the preflight is offered and a chain routes on, "+
					"and something this long is not a tag",
					types.ErrInvalidConfig, ch.Label, domainTagMaxLen)
			}
		}
	}
	return nil
}

// hasDisallowedWhitespace reports whether s contains whitespace other
// than a plain space. A space inside a multi-word tag is fine and
// already handled by normalising; a newline, tab or carriage return is
// not whitespace inside a tag, it is the operator's text landing
// somewhere a tag was supposed to be one word.
func hasDisallowedWhitespace(s string) bool {
	for _, r := range s {
		if r != ' ' && unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

// validateQueueMode rejects an unrecognised gateway.queue_mode at
// boot. The parser defaults anything unknown to "serial", which is
// the safe mode — but an operator who wrote "debounce_ms" or
// "Debounce " and got silent serialisation would have no way to tell
// their setting was ignored.
//
// The names are duplicated here rather than imported: pkg/config is
// below internal/gateway and must not depend on it.
//
// internal/gateway CAN see this package, so the agreement between the
// two lists is asserted from there rather than hoped for — a mode
// added to one and not the other fails at boot on a config the
// documentation says is valid, which is how "smart" first behaved.
func validateQueueMode(mode string) error {
	switch mode {
	case "", "serial", "latest", "debounce", "off", "smart":
		return nil
	default:
		return fmt.Errorf("%w: gateway.queue_mode = %q; want one of serial, latest, debounce, off, smart",
			types.ErrInvalidConfig, mode)
	}
}

// validateSandboxRequire fails load on an unknown mechanism, because a
// misspelt requirement would otherwise require nothing.
func validateSandboxRequire(names []string) error {
	for _, name := range names {
		if !slices.Contains(SandboxMechanisms, name) {
			return fmt.Errorf("%w: sandbox.require: unknown mechanism %q; want one of %s",
				types.ErrInvalidConfig, name, strings.Join(SandboxMechanisms, ", "))
		}
	}
	return nil
}

// validateContextConfig rejects context-budget settings that would
// misbehave quietly rather than loudly. Every field here is optional,
// so only explicitly-set values are checked.
func validateContextConfig(c ContextConfig) error {
	for _, f := range []struct {
		name string
		val  *int
	}{
		{"tail_tokens", c.TailTokens},
		{"history_tool_result_bytes", c.HistoryToolResultBytes},
		{"response_reserve_tokens", c.ResponseReserveTokens},
		{"compact_keep_messages", c.CompactKeepMessages},
		{"compact_trigger_tokens", c.CompactTriggerTokens},
		{"compact_max_summary_tokens", c.CompactMaxSummaryTokens},
		{"compact_tool_result_bytes", c.CompactToolResultBytes},
	} {
		if f.val != nil && *f.val < 0 {
			return fmt.Errorf("%w: compute.context.%s must not be negative (got %d)",
				types.ErrInvalidConfig, f.name, *f.val)
		}
	}
	// A summary larger than the whole verbatim budget means the
	// compacted head crowds out the recent exchange it was supposed
	// to make room for — the opposite of what compaction is for.
	if c.CompactMaxSummaryTokens != nil && c.TailTokens != nil &&
		*c.TailTokens > 0 && *c.CompactMaxSummaryTokens >= *c.TailTokens {
		return fmt.Errorf("%w: compute.context.compact_max_summary_tokens (%d) must be smaller than tail_tokens (%d), else the summary crowds out the conversation it summarises",
			types.ErrInvalidConfig, *c.CompactMaxSummaryTokens, *c.TailTokens)
	}
	return nil
}

// validateProviderBackups enforces two invariants on the implicit
// chain built from ProviderConfig.Backup pointers: every Backup
// value must reference an existing label, and walking the chain
// from any starting provider must terminate — no cycles.
func validateProviderBackups(providers []ProviderConfig) error {
	labels := make(map[string]bool, len(providers))
	for _, p := range providers {
		if p.Label == "" {
			continue
		}
		labels[p.Label] = true
	}
	for _, p := range providers {
		if p.Backup == "" {
			continue
		}
		if !labels[p.Backup] {
			return fmt.Errorf("%w: provider %q has backup=%q which is not a defined provider label", types.ErrInvalidConfig, p.Label, p.Backup)
		}
	}
	// Cycle detection: walk each starting point and bail if we
	// revisit. Bound the walk by the provider count to handle the
	// pathological case defensively.
	indexByLabel := make(map[string]int, len(providers))
	for i, p := range providers {
		indexByLabel[p.Label] = i
	}
	for _, start := range providers {
		if start.Backup == "" {
			continue
		}
		seen := map[string]bool{start.Label: true}
		cur := start.Backup
		for range providers {
			if seen[cur] {
				return fmt.Errorf("%w: provider backup chain has a cycle starting at %q (revisits %q)", types.ErrInvalidConfig, start.Label, cur)
			}
			seen[cur] = true
			idx, ok := indexByLabel[cur]
			if !ok {
				break
			}
			next := providers[idx].Backup
			if next == "" {
				break
			}
			cur = next
		}
	}
	return nil
}

func findConfigPath(explicit string) (string, error) {
	if explicit != "" {
		if _, err := os.Stat(explicit); err != nil {
			return "", fmt.Errorf("%w: config file %q: %w", types.ErrInvalidConfig, explicit, err)
		}
		return explicit, nil
	}
	if p := os.Getenv("LOBSLAW_CONFIG"); p != "" {
		if _, err := os.Stat(p); err != nil {
			return "", fmt.Errorf("%w: LOBSLAW_CONFIG=%q: %w", types.ErrInvalidConfig, p, err)
		}
		return p, nil
	}
	candidates := []string{"./config.toml"}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		candidates = append(candidates, filepath.Join(xdg, "lobslaw", "config.toml"))
	} else if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".config", "lobslaw", "config.toml"))
	}

	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("%w: stat %s: %w", types.ErrInvalidConfig, c, err)
		}
	}
	return "", nil
}

// Two shapes for one key.
//
// koanf builds its own decoder when handed none, and that default is
// load-bearing: StringToTimeDurationHookFunc is what turns "5m" into a
// time.Duration, and TextUnmarshallerHookFunc is what lets
// types.TrustTier read "public". Supplying a DecoderConfig REPLACES
// that default wholesale, so both have to be restated here — dropping
// either would silently stop parsing values this config is full of.
//
// Result and TagName are deliberately absent: UnmarshalWithConf sets
// them itself after this returns, and setting them here would be two
// places deciding one thing.
func decoderConfig() *mapstructure.DecoderConfig {
	return &mapstructure.DecoderConfig{
		DecodeHook: mapstructure.ComposeDecodeHookFunc(
			mapstructure.StringToTimeDurationHookFunc(),
			mapstructure.TextUnmarshallerHookFunc(),
			stringToRoleConfigHook(),
			mapstructure.StringToSliceHookFunc(","),
		),
		Metadata:         nil,
		WeaklyTypedInput: true,
	}
}

// stringToRoleConfigHook lets a role be written as a bare provider
// label or as a table.
//
//	main         = "qwen-flash"
//	command_risk = { provider = "qwen-flash", timeout = "15s" }
//
// The string form is not a legacy shape to be migrated off: it is the
// right way to write a role that has nothing to say beyond which
// provider serves it, which is most of them. Widening it here rather
// than asking every deployment to rewrite working config is the whole
// point — a config change that breaks every existing file to add an
// optional field is a bad trade.
func stringToRoleConfigHook() mapstructure.DecodeHookFuncType {
	roleType := reflect.TypeFor[RoleConfig]()
	return func(from, to reflect.Type, data any) (any, error) {
		if to != roleType || from.Kind() != reflect.String {
			return data, nil
		}
		label, ok := data.(string)
		if !ok {
			return data, nil
		}
		return RoleConfig{Provider: label}, nil
	}
}
