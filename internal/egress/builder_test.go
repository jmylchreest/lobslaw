package egress

import (
	"slices"
	"sort"
	"strings"
	"testing"

	smokeacl "github.com/stripe/smokescreen/pkg/smokescreen/acl/v1"

	"github.com/jmylchreest/lobslaw/pkg/config"
)

func TestBuildExtractsHostsFromProviderEndpoints(t *testing.T) {
	t.Parallel()
	in := ACLInputs{
		Providers: []config.ProviderConfig{
			{Label: "minimax-m2.7", Endpoint: "https://api.minimax.io/v1"},
			{Label: "qwen", Endpoint: "https://openrouter.ai/api/v1"},
		},
	}
	got := Build(in)
	if hosts := got.Roles["llm"]; !equalSet(hosts, []string{"api.minimax.io", "openrouter.ai"}) {
		t.Errorf("llm hosts = %v", hosts)
	}
	if hosts := got.Roles["llm/minimax-m2.7"]; !equalSet(hosts, []string{"api.minimax.io"}) {
		t.Errorf("llm/minimax-m2.7 hosts = %v", hosts)
	}
}

func TestBuildOAuthRolesScopedToProviderHosts(t *testing.T) {
	t.Parallel()
	in := ACLInputs{
		OAuthProviders: map[string]OAuthEndpoints{
			"google": {
				DeviceAuthEndpoint: "https://oauth2.googleapis.com/device/code",
				TokenEndpoint:      "https://oauth2.googleapis.com/token",
			},
			"github": {
				DeviceAuthEndpoint: "https://github.com/login/device/code",
				TokenEndpoint:      "https://github.com/login/oauth/access_token",
			},
		},
	}
	got := Build(in)
	if hosts := got.Roles["oauth/google"]; !equalSet(hosts, []string{"oauth2.googleapis.com"}) {
		t.Errorf("oauth/google = %v", hosts)
	}
	if hosts := got.Roles["oauth/github"]; !equalSet(hosts, []string{"github.com"}) {
		t.Errorf("oauth/github = %v", hosts)
	}
}

func TestBuildTelegramAlwaysAddsAPIHost(t *testing.T) {
	t.Parallel()
	in := ACLInputs{
		Channels: []config.GatewayChannelConfig{{Type: "telegram"}},
	}
	got := Build(in)
	if hosts := got.Roles["gateway/telegram"]; !equalSet(hosts, []string{"api.telegram.org"}) {
		t.Errorf("gateway/telegram = %v", hosts)
	}
}

// signal-cli reaches Signal's service hosts and nothing else; no
// wildcard, so a lookalike subdomain is not covered.
func TestBuildSignalAddsOnlySignalServiceHosts(t *testing.T) {
	t.Parallel()
	got := Build(ACLInputs{Channels: []config.GatewayChannelConfig{{Type: "signal"}}})
	hosts := got.Roles[SignalRole]
	if !equalSet(hosts, SignalServiceHosts) {
		t.Errorf("%s = %v", SignalRole, hosts)
	}
	for _, h := range hosts {
		if strings.Contains(h, "*") || !strings.HasSuffix(h, ".signal.org") {
			t.Errorf("host %q is not an exact signal.org host", h)
		}
	}
}

func TestBuildEmailAddsOnlyItsMailServers(t *testing.T) {
	t.Parallel()
	got := Build(ACLInputs{Channels: []config.GatewayChannelConfig{{Type: "email", IMAPAddr: "imap.example.net:993", SMTPAddr: "smtp.example.net:465"}}})
	if hosts := got.Roles[EmailRole]; !equalSet(hosts, []string{"imap.example.net", "smtp.example.net"}) {
		t.Errorf("%s = %v", EmailRole, hosts)
	}
	shared := Build(ACLInputs{Channels: []config.GatewayChannelConfig{{Type: "email", IMAPAddr: "mail.example.net:993", SMTPAddr: "mail.example.net:587"}}})
	if hosts := shared.Roles[EmailRole]; !equalSet(hosts, []string{"mail.example.net"}) {
		t.Errorf("one server for both: %s = %v", EmailRole, hosts)
	}
}

func TestBuildSkillsPerManifest(t *testing.T) {
	t.Parallel()
	in := ACLInputs{
		SkillNetworks: map[string][]string{
			"gws-workspace": {"oauth2.googleapis.com", "*.googleapis.com"},
			"silent-skill":  nil,
		},
	}
	got := Build(in)
	if hosts := got.Roles["skill/gws-workspace"]; !equalSet(hosts, []string{"oauth2.googleapis.com", "*.googleapis.com"}) {
		t.Errorf("skill/gws-workspace = %v", hosts)
	}
	if _, ok := got.Roles["skill/silent-skill"]; !ok {
		t.Error("skill/silent-skill role should be registered (with nil hosts) so deny is reported with a useful message")
	}
}

func TestBuildClawhubDefaultsBinaryHosts(t *testing.T) {
	t.Parallel()
	got := Build(ACLInputs{ClawhubBaseURL: "https://clawhub.ai"})
	hosts := got.Roles["clawhub"]
	if len(hosts) == 0 {
		t.Fatal("clawhub role should have hosts")
	}
	wantContains := []string{"clawhub.ai", "github.com", "objects.githubusercontent.com"}
	for _, w := range wantContains {
		if !contains(hosts, w) {
			t.Errorf("clawhub hosts missing %q (got %v)", w, hosts)
		}
	}
}

func TestBuildFetchURLPermissiveByDefault(t *testing.T) {
	t.Parallel()
	got := Build(ACLInputs{})
	if !got.Permissive["fetch_url"] {
		t.Error("fetch_url should be permissive when no allowlist declared")
	}
	if _, set := got.Roles["fetch_url"]; set {
		t.Error("permissive fetch_url shouldn't have an explicit Roles entry")
	}
}

func TestBuildFetchURLLockedDownWhenConfigured(t *testing.T) {
	t.Parallel()
	got := Build(ACLInputs{FetchURLAllowHosts: []string{"api.example.com", "*.docs.example.com"}})
	if got.Permissive["fetch_url"] {
		t.Error("fetch_url should NOT be permissive when allowlist is set")
	}
	if hosts := got.Roles["fetch_url"]; !equalSet(hosts, []string{"api.example.com", "*.docs.example.com"}) {
		t.Errorf("fetch_url hosts = %v", hosts)
	}
}

// The web_search role was documented long before it existed, so the
// builtin talked to the internet outside the proxy entirely. Unlike
// fetch_url there is no permissive fallback: the hosts it may reach
// are exactly the backends config declared.
func TestBuildWebSearchRole(t *testing.T) {
	t.Parallel()
	got := Build(ACLInputs{WebSearchHosts: []string{"searxng", "api.exa.ai"}})
	if hosts := got.Roles["web_search"]; !equalSet(hosts, []string{"searxng", "api.exa.ai"}) {
		t.Errorf("web_search hosts = %v", hosts)
	}
	if got.Permissive["web_search"] {
		t.Error("web_search must not be permissive; its host set is fully derived")
	}
}

func TestBuildWebSearchRoleAbsentWithoutProviders(t *testing.T) {
	t.Parallel()
	got := Build(ACLInputs{})
	if _, set := got.Roles["web_search"]; set {
		t.Error("a node with no search provider should get no web_search role — fail closed")
	}
}

func TestHostOfHandlesBareHostnames(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"https://api.minimax.io/v1": "api.minimax.io",
		"http://localhost:8080":     "localhost",
		"clawhub.ai":                "clawhub.ai", // bare; passes through
		"":                          "",
	}
	for in, want := range cases {
		if got := hostOf(in); got != want {
			t.Errorf("hostOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func equalSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	aa := append([]string(nil), a...)
	bb := append([]string(nil), b...)
	sort.Strings(aa)
	sort.Strings(bb)
	for i := range aa {
		if aa[i] != bb[i] {
			return false
		}
	}
	return true
}

func contains(haystack []string, needle string) bool {
	return slices.Contains(haystack, needle)
}

// The catalog fetcher calls egress.For("modelsdev"). Without a
// matching role the proxy refused it, auto_capabilities logged
// "Request rejected by proxy", and every opted-in provider silently
// fell back to hand-declared capabilities — a feature wired end to
// end except for the line that let it out of the box.
func TestModelDiscoveryGetsAnEgressRoleWhenAsked(t *testing.T) {
	t.Parallel()
	rules := Build(ACLInputs{
		WantsModelDiscovery: true,
		ModelsDevURL:        "https://models.dev/api.json",
	})
	hosts, ok := rules.Roles["modelsdev"]
	if !ok {
		t.Fatal("no modelsdev role; the catalog fetch is refused by our own proxy")
	}
	if len(hosts) != 1 || hosts[0] != "models.dev" {
		t.Errorf("modelsdev hosts = %v, want just the catalog host", hosts)
	}
}

// A node that never fetches the catalog should not be allowed to.
func TestNoDiscoveryRoleWhenNobodyOptedIn(t *testing.T) {
	t.Parallel()
	rules := Build(ACLInputs{ModelsDevURL: "https://models.dev/api.json"})
	if _, ok := rules.Roles["modelsdev"]; ok {
		t.Error("a node with no auto_capabilities provider carries an allowance it never uses")
	}
}

// A private mirror gets the allowance instead of the public host —
// otherwise an operator pointing at their own catalog is refused by
// the proxy while the public one they are not using is permitted.
func TestAPrivateCatalogMirrorGetsTheAllowance(t *testing.T) {
	t.Parallel()
	rules := Build(ACLInputs{
		WantsModelDiscovery: true,
		ModelsDevURL:        "https://catalog.internal.example.com/api.json",
	})
	if got := rules.Roles["modelsdev"]; len(got) != 1 || got[0] != "catalog.internal.example.com" {
		t.Errorf("modelsdev hosts = %v, want the mirror", got)
	}
}

// A builtin embedding model is DOWNLOADED, and a download that the
// policy has no rule for is denied.
//
// The "embedding" role already existed and is the wrong one: it carries
// the LLM provider hosts, because it is the allowance for CALLING an
// embedding API. A model comes from a mirror. Reusing it would have
// granted the wrong hosts and denied the right one.
//
// This is the same failure the modelsdev role was added to fix — wired
// end to end except for the line that lets it out of the box — and it
// happened again here, so it gets a test.
func TestABuiltinModelDownloadGetsItsOwnRole(t *testing.T) {
	t.Parallel()
	rules := Build(ACLInputs{EmbeddingModelURL: "https://models.example.org/e5/base"})
	hosts, ok := rules.Roles["embedding-model"]
	if !ok {
		t.Fatal("no embedding-model role; the download would be denied under Enforce")
	}
	if len(hosts) != 1 || hosts[0] != "models.example.org" {
		t.Errorf("embedding-model hosts = %v, want [models.example.org]", hosts)
	}
	// It must NOT be conflated with the API-calling role.
	if _, clash := rules.Roles["embedding"]; clash && len(rules.Roles["embedding"]) > 0 {
		for _, h := range rules.Roles["embedding"] {
			if h == "models.example.org" {
				t.Error("the download host leaked into the embedding API role")
			}
		}
	}
}

// A node that ships its model on disk fetches nothing, so it must carry
// no allowance for fetching one. An unconditional rule would widen
// every air-gapped node's egress for a feature it does not use.
func TestNoDownloadURLGrantsNoModelEgress(t *testing.T) {
	t.Parallel()
	rules := Build(ACLInputs{})
	if hosts, ok := rules.Roles["embedding-model"]; ok {
		t.Errorf("embedding-model role granted with no download_url: %v", hosts)
	}
}

// GitHub serves release assets from a CDN on a different host, so the
// obvious implementation — allow the configured host — grants nothing
// usable and the fetch dies with "Request rejected by proxy" on a
// policy that reads correctly.
//
// Found by pointing a node at our own release mirror and watching it
// fail to boot.
func TestAGitHubReleaseDownloadAllowsItsRedirectHosts(t *testing.T) {
	t.Parallel()
	rules := Build(ACLInputs{
		EmbeddingModelURL: "https://github.com/jmylchreest/lobslaw/releases/download/models-all-MiniLM-L6-v2",
	})
	hosts := rules.Roles["embedding-model"]
	for _, want := range []string{"github.com", "release-assets.githubusercontent.com"} {
		found := false
		for _, h := range hosts {
			if h == want {
				found = true
			}
		}
		if !found {
			t.Errorf("embedding-model hosts %v are missing %q", hosts, want)
		}
	}
}

// A non-GitHub mirror gets ONLY its own host. The redirect allowance is
// specific to a host known to redirect, not a general widening.
func TestANonGitHubMirrorGetsOnlyItsOwnHost(t *testing.T) {
	t.Parallel()
	rules := Build(ACLInputs{EmbeddingModelURL: "https://models.example.org/e5"})
	if got := rules.Roles["embedding-model"]; len(got) != 1 || got[0] != "models.example.org" {
		t.Errorf("hosts = %v, want [models.example.org]", got)
	}
}

// HuggingFace is where public checkpoints live and what
// docs/user/configuration/reference.md tells a new operator to put in
// download_url — and every /resolve/main/<file> URL answers 302 to a
// signed CDN host. Allowing only huggingface.co therefore denied the
// documented configuration: the node died at boot on a URL copied
// verbatim out of our own docs, reporting a missing safetensors file
// for a repository it had never reached.
func TestAHuggingFaceDownloadAllowsItsCDNHosts(t *testing.T) {
	t.Parallel()
	for _, base := range []string{
		"https://huggingface.co/sentence-transformers/all-MiniLM-L6-v2/resolve/main",
		"https://hf.co/intfloat/multilingual-e5-base/resolve/main",
	} {
		rules := Build(ACLInputs{EmbeddingModelURL: base})
		hosts := rules.Roles["embedding-model"]
		for _, want := range []string{"*.hf.co", "*.huggingface.co"} {
			found := false
			for _, h := range hosts {
				if h == want {
					found = true
				}
			}
			if !found {
				t.Errorf("%s: embedding-model hosts %v are missing %q", base, hosts, want)
			}
		}
	}
}

// The wildcard has to actually match the hosts it was added for, which
// is a property of smokescreen's glob semantics rather than of the
// string we emit. us.aws.cdn.hf.co is two labels deep, so a matcher
// that only accepted one would compile, read correctly, and still deny
// every download.
func TestTheHuggingFaceWildcardMatchesRealCDNHosts(t *testing.T) {
	t.Parallel()
	rules := Build(ACLInputs{
		EmbeddingModelURL: "https://huggingface.co/sentence-transformers/all-MiniLM-L6-v2/resolve/main",
	})
	acl := buildSmokescreenACL(rules, nil)
	for _, host := range []string{
		"us.aws.cdn.hf.co",       // Xet-backed repos, US
		"eu.aws.cdn.hf.co",       // Xet-backed repos, EU
		"cdn-lfs.hf.co",          // LFS-backed repos
		"cdn-lfs-us-1.hf.co",     // LFS, regional shard
		"transfer.xethub.hf.co",  // Xet bridge
		"cdn-lfs.huggingface.co", // repos predating the hf.co domain
	} {
		decision, err := acl.Decide("embedding-model", host)
		if err != nil {
			t.Fatalf("Decide(%q): %v", host, err)
		}
		if decision.Result == smokeacl.Deny {
			t.Errorf("%s denied: %s", host, decision.Reason)
		}
	}
}

// The allowance is to HuggingFace, not to wherever a redirect points.
// A wildcard that had been written "*.co" or applied unconditionally
// would pass the tests above and grant most of the internet.
func TestTheHuggingFaceAllowanceDoesNotLeakToOtherHosts(t *testing.T) {
	t.Parallel()
	rules := Build(ACLInputs{
		EmbeddingModelURL: "https://huggingface.co/sentence-transformers/all-MiniLM-L6-v2/resolve/main",
	})
	acl := buildSmokescreenACL(rules, nil)
	for _, host := range []string{
		"evil.example.com",
		"huggingface.co.evil.example.com",
		"cdn.example.co",
	} {
		decision, err := acl.Decide("embedding-model", host)
		if err != nil {
			t.Fatalf("Decide(%q): %v", host, err)
		}
		if decision.Result != smokeacl.Deny {
			t.Errorf("%s was allowed under the HuggingFace model allowance", host)
		}
	}
}

// remote_ssh dialled straight out before this, so the one tool whose
// purpose is reaching off the box was the one the ACL never saw.
//
// One role per remote, not a shared one: a session for web01 must not
// be dialleable at db02's address, which is most of the property worth
// having.
func TestEachRemoteGetsItsOwnRoleAndHost(t *testing.T) {
	t.Parallel()

	rules := Build(ACLInputs{
		Remotes: []config.RemoteConfig{
			{Name: "go", Host: "devbox-go.lan"},
			{Name: "rust", Host: "devbox-rust.lan"},
			{Name: "", Host: "nameless.lan"}, // skipped
			{Name: "hostless", Host: ""},     // skipped
		},
	})

	if got := rules.Roles["remote/go"]; len(got) != 1 || got[0] != "devbox-go.lan" {
		t.Errorf(`Roles["remote/go"] = %v, want [devbox-go.lan]`, got)
	}
	if got := rules.Roles["remote/rust"]; len(got) != 1 || got[0] != "devbox-rust.lan" {
		t.Errorf(`Roles["remote/rust"] = %v, want [devbox-rust.lan]`, got)
	}
	// The point of per-remote roles: go's role cannot reach rust's host.
	for _, h := range rules.Roles["remote/go"] {
		if h == "devbox-rust.lan" {
			t.Error("remote/go may reach rust's host; the roles are not separated")
		}
	}
	if _, ok := rules.Roles["remote/"]; ok {
		t.Error("a remote with no name produced a role")
	}
	if _, ok := rules.Roles["remote/hostless"]; ok {
		t.Error("a remote with no host produced a role with an empty allowlist")
	}
}
