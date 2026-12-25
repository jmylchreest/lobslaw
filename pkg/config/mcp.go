package config

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

// MCPTransport is how lobslaw reaches a server, chosen by which field is set.
type MCPTransport string

// The transports: a spawned subprocess, or a server someone else runs.
const (
	MCPTransportStdio MCPTransport = "stdio"
	MCPTransportSSE   MCPTransport = "sse"
)

// DefaultMCPTrustTier applies when none is declared: nothing is known about where arguments go.
const DefaultMCPTrustTier = types.TrustPublic

// MCPCatalogDispatcher advertises the server as one model-facing tool.
const MCPCatalogDispatcher = "dispatcher"

// mcpRemoteScheme has no loopback exemption: that is the line that reaches production.
const mcpRemoteScheme = "https"

const authorizationHeader = "Authorization"

// The named MCP config errors, for errors.Is at boot and in mcp_add.
var (
	ErrMCPTransportConflict = errors.New("mcp: a server takes either url (remote) or command (stdio), not both")
	ErrMCPNoTransport       = errors.New("mcp: a server needs a url (remote) or a command (stdio)")
	ErrMCPRemoteDisabled    = errors.New("mcp: remote servers are off; a url needs [mcp] allow_remote = true")
	ErrMCPInsecureURL       = errors.New("mcp: a remote server url must use https, loopback included")
	ErrMCPInvalidURL        = errors.New("mcp: remote server url is not usable")
	ErrMCPHostNotAllowed    = errors.New("mcp: host is not one a configured remote server reaches")
	ErrURLDetailWithheld    = errors.New("request failed; detail withheld because it may carry a url")
)

// urlFreeCauses are stdlib causes whose text never holds a url.
var urlFreeCauses = []error{context.Canceled, context.DeadlineExceeded, io.EOF, io.ErrUnexpectedEOF}

// Validate applies the rule set boot and runtime additions share.
func (c MCPConfig) Validate() error {
	for _, name := range slices.Sorted(maps.Keys(c.Servers)) {
		s := c.Servers[name]
		if s.Disabled {
			continue
		}
		if err := s.Validate(c.AllowRemote); err != nil {
			return fmt.Errorf("%w: [mcp.servers.%s]: %w", types.ErrInvalidConfig, name, err)
		}
	}
	return nil
}

// Remote reports whether the server is reached over HTTP rather than spawned.
func (s MCPServerConfig) Remote() bool { return strings.TrimSpace(s.URL) != "" }

// Transport names the wire this entry selects.
func (s MCPServerConfig) Transport() MCPTransport {
	if s.Remote() {
		return MCPTransportSSE
	}
	return MCPTransportStdio
}

// EffectiveMCPTrustTier is a server's declared trust_tier, or DefaultMCPTrustTier when unset.
func EffectiveMCPTrustTier(declared types.TrustTier) types.TrustTier {
	if declared == types.TrustUnset {
		return DefaultMCPTrustTier
	}
	return declared
}

// validateReadOnlyTools refuses blank and repeated names, which would hide a typo.
func validateReadOnlyTools(names []string) error {
	seen := make(map[string]struct{}, len(names))
	for _, n := range names {
		if strings.TrimSpace(n) == "" || n != strings.TrimSpace(n) {
			return fmt.Errorf("mcp: read_only_tools entry %q must be a tool name without spaces", n)
		}
		if _, dup := seen[n]; dup {
			return fmt.Errorf("mcp: read_only_tools lists %q twice", n)
		}
		seen[n] = struct{}{}
	}
	return nil
}

// validateToolRisk refuses blank names and tiers that cannot raise a tool.
func validateToolRisk(m map[string]types.RiskTier) error {
	for _, name := range slices.Sorted(maps.Keys(m)) {
		tier := m[name]
		if strings.TrimSpace(name) == "" || name != strings.TrimSpace(name) {
			return fmt.Errorf("mcp: tool_risk entry %q must be a tool name without spaces", name)
		}
		if !tier.IsValid() {
			return fmt.Errorf("mcp: tool_risk %q is %q; use communicating or irreversible", name, string(tier))
		}
		if tier == types.RiskReversible {
			return fmt.Errorf("mcp: tool_risk %q can only raise a tool to irreversible; use read_only_tools for reads", name)
		}
	}
	return nil
}

// Validate refuses neither shape, both shapes, or remote without allow_remote.
func (s MCPServerConfig) Validate(allowRemote bool) error {
	remote, local := s.Remote(), strings.TrimSpace(s.Command) != ""
	switch {
	case remote && local:
		return ErrMCPTransportConflict
	case !remote && !local:
		return ErrMCPNoTransport
	}
	if s.Catalog != "" && s.Catalog != "flat" && s.Catalog != MCPCatalogDispatcher {
		return fmt.Errorf("mcp: catalog %q must be flat or dispatcher", s.Catalog)
	}
	if err := validateReadOnlyTools(s.ReadOnlyTools); err != nil {
		return err
	}
	if err := validateToolRisk(s.ToolRisk); err != nil {
		return err
	}
	// A tool can't both change nothing and be irreversible, so one of the two is a mistake.
	for _, n := range s.ReadOnlyTools {
		if s.ToolRisk[n] == types.RiskIrreversible {
			return fmt.Errorf("mcp: %q is in read_only_tools and tool_risk irreversible; keep one", n)
		}
	}
	if s.TrustTier != types.TrustUnset && !s.TrustTier.IsValid() {
		return fmt.Errorf("mcp: trust_tier %d is out of range; use 1..%d or a name (public, private, local)",
			int(s.TrustTier), int(types.MaxTrustTier))
	}
	if local {
		if len(s.Headers) > 0 || len(s.SecretHeaders) > 0 || s.BearerToken != "" {
			return errors.New("mcp: headers are for a remote server; a stdio server takes env")
		}
		return nil
	}
	if !allowRemote {
		return ErrMCPRemoteDisabled
	}
	if _, err := ParseMCPRemoteURL(s.URL); err != nil {
		return err
	}
	switch {
	// install would run a command for a server that never spawns.
	case len(s.Install) > 0:
		return errors.New("mcp: install is for a stdio server's binary; a remote server spawns nothing")
	case len(s.Env) > 0 || len(s.SecretEnv) > 0:
		return errors.New("mcp: env is for a stdio server's process; a remote server takes headers")
	case len(s.Networks) > 0:
		return errors.New("mcp: networks is for a stdio server; a remote server's url is its allowlist")
	case s.NetworkIsolation:
		return errors.New("mcp: network_isolation is for a stdio server; lobslaw makes a remote server's calls itself")
	case s.BearerToken != "" && (hasAuthorization(s.Headers) || hasAuthorization(s.SecretHeaders)):
		return errors.New("mcp: bearer_token and an Authorization header both set; keep one")
	}
	return nil
}

// ParseMCPRemoteURL is the one parse, so the ACL's host and the dialled host cannot differ.
func ParseMCPRemoteURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMCPInvalidURL, RedactURLError(err))
	}
	if u.Scheme != mcpRemoteScheme {
		return nil, fmt.Errorf("%w (got %q)", ErrMCPInsecureURL, u.Scheme)
	}
	port := u.Port()
	// Every trailing dot, so the result reparses to the same host; "." alone leaves none.
	host := strings.TrimRight(strings.ToLower(u.Hostname()), ".")
	switch {
	case u.User != nil:
		return nil, fmt.Errorf("%w: credentials belong in bearer_token or secret_headers, not the url", ErrMCPInvalidURL)
	case u.Opaque != "" || host == "":
		return nil, fmt.Errorf("%w: no host", ErrMCPInvalidURL)
	case strings.Contains(host, "%"):
		return nil, fmt.Errorf("%w: an IPv6 zone names an interface, not a host", ErrMCPInvalidURL)
	}
	u.Host = host
	if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	}
	if port != "" {
		u.Host += ":" + port
	}
	return u, nil
}

// RedactURLError drops the url a *url.Error carries, and its cause unless that cause is known
// to carry none: a malformed redirect's cause quotes the whole Location, key and token included.
// urlFree names a caller's own sentinels, kept so errors.Is still finds them.
func RedactURLError(err error, urlFree ...error) error {
	ue, ok := errors.AsType[*url.Error](err)
	if !ok {
		return err
	}
	cause := ue.Err
	if !causeIsURLFree(cause, urlFree) {
		cause = ErrURLDetailWithheld
	}
	return fmt.Errorf("%s: %w", strings.ToLower(ue.Op), cause)
}

// causeIsURLFree allowlists causes whose text cannot hold a url; anything else is withheld.
func causeIsURLFree(cause error, urlFree []error) bool {
	if _, nested := errors.AsType[*url.Error](cause); nested {
		return false
	}
	if _, isNet := errors.AsType[net.Error](cause); isNet {
		return true
	}
	if _, isCert := errors.AsType[*tls.CertificateVerificationError](cause); isCert {
		return true
	}
	is := func(e error) bool { return errors.Is(cause, e) }
	return slices.ContainsFunc(urlFreeCauses, is) || slices.ContainsFunc(urlFree, is)
}

func hasAuthorization(headers map[string]string) bool {
	for k := range headers {
		if strings.EqualFold(k, authorizationHeader) {
			return true
		}
	}
	return false
}
