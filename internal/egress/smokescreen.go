package egress

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/stripe/smokescreen/pkg/smokescreen"
	smokeacl "github.com/stripe/smokescreen/pkg/smokescreen/acl/v1"
	"github.com/stripe/smokescreen/pkg/smokescreen/conntrack"

	"github.com/jmylchreest/lobslaw/internal/logging"
)

// defaultProxyBindAddr binds the egress proxy to loopback on a
// kernel-assigned port. Loopback is the security property: the proxy
// enforces the egress ACL, and one reachable from off the box is a
// filter somebody else can route through.
const defaultProxyBindAddr = "127.0.0.1:0"

// SmokescreenConfig configures the embedded forward-proxy provider.
// BindAddr is "127.0.0.1:0" by default; tests override to a known
// port. The ACL is built at boot from declared lobslaw config (see
// builder.go) and may be replaced atomically via SetACL on hot-reload.
type SmokescreenConfig struct {
	// BindAddr defaults to "127.0.0.1:0" — kernel-picked ephemeral
	// port on loopback. Operators with stricter requirements can
	// pin a port; the proxy never binds anywhere except loopback.
	BindAddr string

	// ACL is the role → allowed-hostnames map. Roles correspond to
	// the strings passed to egress.For/ForSkill/ForMCP/ForOAuth.
	ACL Rules

	// UpstreamProxy is set when lobslaw runs behind a corporate
	// proxy. Empty string = direct egress. Non-empty must be the
	// full URL ("http://corp-proxy:8080" or "https://...").
	UpstreamProxy string

	// Logger handles smokescreen's diagnostic output. Falls back to
	// a logrus logger that proxies into slog.Default if unset.
	Logger *slog.Logger

	// AllowPrivateRanges disables smokescreen's default RFC1918
	// blocklist. NEVER set in production — it's the difference
	// between "compromised process can SSRF the local network" and
	// "no it can't." Set only by tests that use httptest.Server
	// (which binds loopback) or by the very-narrow "I host my LLM
	// upstream on a private RFC1918 box" deployment, where the
	// operator accepts the SSRF risk in exchange for talking to
	// their own infra.
	AllowPrivateRanges bool

	// AllowRanges adds CIDR blocks to smokescreen's allow-list. The
	// loopback range 127.0.0.0/8 is denied by default even with
	// AllowPrivateRanges (it's flagged as "not global unicast"); a
	// test that needs to talk to httptest.Server adds the loopback
	// CIDR here. Operators in unusual deployments (LLM provider on
	// the same host as lobslaw) might also use this knob.
	AllowRanges []string

	// RemoteAllowRanges admits remote SSH addresses without granting other roles access.
	RemoteAllowRanges []string

	// UDSPath, when non-empty, also serves the proxy on a Unix-domain
	// socket at the given path. Used by subprocesses launched into
	// their own network namespace (manifest network_isolation: true) —
	// they can't reach the parent's TCP loopback but inherit the mount
	// namespace and can dial the UDS. Empty = TCP-only (the default;
	// fine for skills without netns isolation).
	//
	// Path is created with mode 0660. The subprocess sees it via the
	// inherited mount namespace; Landlock must include the parent
	// directory in AllowedPaths for the subprocess to dial it.
	UDSPath string
}

// Rules is the role-to-allowlist map the ACL builder produces.
// Roles use slash-separated identifiers ("skill/gws-workspace",
// "gateway/telegram", "llm", etc). Hostnames use smokescreen glob
// syntax — "*.googleapis.com" matches all subdomains; "api.example.com"
// matches exactly.
type Rules struct {
	// Roles maps role name to allowed hostname patterns. Anything
	// not matching falls through to DefaultAllowedHosts (typically
	// empty in production = deny anything not declared).
	Roles map[string][]string

	// DefaultAllowedHosts handles requests with an unknown role —
	// usually empty (deny). Set to non-empty for permissive dev
	// modes where every role gets the same allowlist.
	DefaultAllowedHosts []string

	// Permissive set means: allow anything that isn't a private IP.
	// Used for the bootstrap "fetch_url" role when operators haven't
	// declared an explicit allowlist.
	Permissive map[string]bool
}

// SmokescreenProvider runs an embedded smokescreen instance on a
// loopback listener and returns http.Clients pre-routed through it.
// Each Client authenticates its role so smokescreen matches the right ACL rule.
type SmokescreenProvider struct {
	bindAddr           string
	listener           net.Listener
	udsListener        net.Listener // nil when UDSPath wasn't set
	udsPath            string
	server             *http.Server
	proxyURL           *url.URL
	upstreamProxy      *url.URL
	allowPrivateRanges bool
	allowRanges        []string
	remoteAllowRanges  []string
	// roleKey signs each role's proxy password, so a caller can only use the role it was given.
	roleKey []byte

	// activeACL is replaced atomically on hot-reload. The proxy's
	// EgressACL points at this; reload swaps the underlying *ACL.
	activeACL atomic.Pointer[smokeacl.ACL]

	logger *slog.Logger

	clientsMu sync.RWMutex
	clients   map[string]*http.Client
}

// NewSmokescreenProvider constructs the provider, starts the proxy
// listener, and returns a ready-to-use Provider. The caller must
// invoke Stop during shutdown to drain the listener cleanly.
func NewSmokescreenProvider(cfg SmokescreenConfig) (*SmokescreenProvider, error) {
	if cfg.BindAddr == "" {
		cfg.BindAddr = defaultProxyBindAddr
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	listener, err := net.Listen("tcp", cfg.BindAddr)
	if err != nil {
		return nil, fmt.Errorf("egress: listen on %q: %w", cfg.BindAddr, err)
	}
	addr := listener.Addr().(*net.TCPAddr)
	if !addr.IP.IsLoopback() {
		_ = listener.Close()
		return nil, fmt.Errorf("egress: refusing to bind on non-loopback %s", addr.IP)
	}

	proxyURL, _ := url.Parse(fmt.Sprintf("http://%s", addr.String()))

	var upstream *url.URL
	if cfg.UpstreamProxy != "" {
		upstream, err = url.Parse(cfg.UpstreamProxy)
		if err != nil {
			_ = listener.Close()
			return nil, fmt.Errorf("egress: parse UpstreamProxy %q: %w", cfg.UpstreamProxy, err)
		}
	}

	p := &SmokescreenProvider{
		bindAddr:           addr.String(),
		listener:           listener,
		proxyURL:           proxyURL,
		upstreamProxy:      upstream,
		logger:             logger,
		allowPrivateRanges: cfg.AllowPrivateRanges,
		allowRanges:        cfg.AllowRanges,
		remoteAllowRanges:  cfg.RemoteAllowRanges,
		roleKey:            make([]byte, sha256.Size),
		clients:            make(map[string]*http.Client),
	}
	_, _ = rand.Read(p.roleKey)

	acl := buildSmokescreenACL(cfg.ACL, logger)
	p.activeACL.Store(acl)

	scfg, err := buildSmokescreenConfig(p, false)
	if err != nil {
		_ = listener.Close()
		return nil, err
	}
	scfg.Listener = listener

	var remoteCfg *smokescreen.Config
	if len(p.remoteAllowRanges) > 0 {
		remoteCfg, err = buildSmokescreenConfig(p, true)
		if err != nil {
			_ = listener.Close()
			return nil, err
		}
	}
	p.server = &http.Server{
		ErrorLog:          logging.StandardLogger(logger, slog.LevelError),
		Handler:           buildSmokescreenHandler(p, scfg, remoteCfg),
		ReadHeaderTimeout: proxyReadHeaderTimeout,
	}
	go func() {
		if serveErr := p.server.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			logger.Error("egress: proxy server exited", "err", serveErr)
		}
	}()

	// Optional UDS listener for netns-isolated subprocesses.
	if cfg.UDSPath != "" {
		// Remove any stale socket from a prior crash so Listen
		// doesn't fail with "address already in use." The socket
		// is process-private (we're the only user), so unlinking
		// is safe.
		_ = os.Remove(cfg.UDSPath)
		udsListener, udsErr := net.Listen("unix", cfg.UDSPath)
		if udsErr != nil {
			_ = listener.Close()
			return nil, fmt.Errorf("egress: listen on UDS %q: %w", cfg.UDSPath, udsErr)
		}
		if chmodErr := os.Chmod(cfg.UDSPath, 0o660); chmodErr != nil {
			_ = udsListener.Close()
			_ = listener.Close()
			return nil, fmt.Errorf("egress: chmod UDS %q: %w", cfg.UDSPath, chmodErr)
		}
		p.udsListener = udsListener
		p.udsPath = cfg.UDSPath
		go func() {
			if serveErr := p.server.Serve(udsListener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
				logger.Error("egress: UDS proxy server exited", "err", serveErr)
			}
		}()
		logger.Info("egress: smokescreen UDS listener started", "path", cfg.UDSPath)
	}

	logger.Info("egress: smokescreen proxy started",
		"bind", addr.String(),
		"roles", len(cfg.ACL.Roles),
		"upstream_proxy", cfg.UpstreamProxy,
	)
	return p, nil
}

// For returns a Client for the given role. Clients are cached per
// role for the lifetime of the provider — the underlying transport
// is heavy and reusing it keeps connection pooling effective.
func (p *SmokescreenProvider) For(role string) Client {
	p.clientsMu.RLock()
	c, ok := p.clients[role]
	p.clientsMu.RUnlock()
	if ok {
		return p.smokeClient(c, role)
	}

	p.clientsMu.Lock()
	defer p.clientsMu.Unlock()
	if c, ok := p.clients[role]; ok {
		return p.smokeClient(c, role)
	}
	c = p.buildClient(role)
	p.clients[role] = c
	return p.smokeClient(c, role)
}

// smokeClient wraps c with the role credentials DialContext needs.
func (p *SmokescreenProvider) smokeClient(c *http.Client, role string) *smokeClient {
	user := p.roleUser(role)
	password, _ := user.Password()
	auth := base64.StdEncoding.EncodeToString([]byte(role + ":" + password))
	return &smokeClient{client: c, role: role, bindAddr: p.bindAddr, proxyAuth: "Basic " + auth}
}

// roleUser is the proxy username and password that authenticate role.
func (p *SmokescreenProvider) roleUser(role string) *url.Userinfo {
	mac := hmac.New(sha256.New, p.roleKey)
	mac.Write([]byte(role))
	return url.UserPassword(role, base64.RawURLEncoding.EncodeToString(mac.Sum(nil)))
}

// SetACL replaces the live ACL atomically. Used by Phase E.6 to
// regenerate rules on config hot-reload without bouncing the proxy.
// Existing in-flight requests keep their pre-swap decisions — only
// new requests see the new rules.
func (p *SmokescreenProvider) SetACL(rules Rules) {
	p.activeACL.Store(buildSmokescreenACL(rules, p.logger))
	p.logger.Info("egress: ACL hot-reloaded", "roles", len(rules.Roles))
}

// Stop shuts down the proxy listener(s). Idempotent.
func (p *SmokescreenProvider) Stop(ctx context.Context) error {
	if p.server == nil {
		return nil
	}
	err := p.server.Shutdown(ctx)
	if p.udsPath != "" {
		_ = os.Remove(p.udsPath)
	}
	return err
}

// SubprocessProxyURL returns the HTTPS_PROXY URL for a subprocess acting as role.
// Its password is the role's secret, so the subprocess cannot claim a different role.
func (p *SmokescreenProvider) SubprocessProxyURL(role string) string {
	u := *p.proxyURL
	u.User = p.roleUser(role)
	return u.String()
}

// SubprocessUDSProxyURL is SubprocessProxyURL for the Unix socket, or "" without one.
// The sandbox helper rewrites it to a loopback URL served by its relay, and the
// runtime sends role and secret from that URL as Proxy-Authorization Basic credentials.
func (p *SmokescreenProvider) SubprocessUDSProxyURL(role string) string {
	if p.udsPath == "" {
		return ""
	}
	password, _ := p.roleUser(role).Password()
	return "unix://" + p.udsPath + "?" + url.Values{"role": {role}, "secret": {password}}.Encode()
}

// buildClient constructs the per-role http.Client. net/http sends the proxy URL's
// credentials on CONNECT and on plain HTTP requests alike.
func (p *SmokescreenProvider) buildClient(role string) *http.Client {
	proxy := *p.proxyURL
	proxy.User = p.roleUser(role)
	transport := &http.Transport{
		Proxy:                  http.ProxyURL(&proxy),
		OnProxyConnectResponse: typeProxyRefusal,
		MaxIdleConns:           proxyMaxIdleConns,
		MaxIdleConnsPerHost:    proxyMaxIdleConnsPerHost,
		IdleConnTimeout:        proxyIdleConnTimeout,
		TLSHandshakeTimeout:    proxyTLSHandshakeTimeout,
		// No ResponseHeaderTimeout: a non-streamed reply sends headers only when generation ends.
	}
	return &http.Client{Transport: transport, Timeout: DefaultTimeout}
}

// ErrProxyRefused matches an HTTPS request the egress proxy refused to tunnel, such as an ACL denial.
var ErrProxyRefused = errors.New("egress: proxy refused the tunnel")

// proxyRefusal keeps net/http's text for a refused CONNECT, which callers match on, and adds ErrProxyRefused.
type proxyRefusal struct{ text string }

func (e proxyRefusal) Error() string        { return e.text }
func (e proxyRefusal) Is(target error) bool { return target == ErrProxyRefused }

// typeProxyRefusal runs before net/http's own status check; the proxy is ours, so its reason holds no url.
func typeProxyRefusal(_ context.Context, _ *url.URL, _ *http.Request, resp *http.Response) error {
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	_, text, ok := strings.Cut(resp.Status, " ")
	if !ok {
		text = "unknown status code"
	}
	return proxyRefusal{text: text}
}

// smokeClient is the per-role Client returned to call sites.
type smokeClient struct {
	client *http.Client
	role   string
	// bindAddr is where the proxy listens. Held rather than reached
	// for through the provider so a client stays usable after the
	// provider it came from has been replaced by a hot reload.
	bindAddr string
	// proxyAuth is the Proxy-Authorization value DialContext sends.
	proxyAuth string
}

func (c *smokeClient) HTTPClient() *http.Client { return c.client }
func (c *smokeClient) Role() string             { return c.role }

// roleFromRequest returns the role in Proxy-Authorization Basic credentials. The password
// must be that role's secret; any other value is refused, and smokescreen denies the request.
func (p *SmokescreenProvider) roleFromRequest(req *http.Request) (string, error) {
	user, password, ok := proxyBasicAuth(req)
	if !ok || user == "" {
		return "", smokescreen.MissingRoleError("no Proxy-Authorization role")
	}
	if p.rolePasswordMatches(user, password) {
		return user, nil
	}
	// Subprocess libraries may leave the escaped slash in "skill%2Fname".
	if role, err := decodeRole(user); err == nil && role != user && p.rolePasswordMatches(role, password) {
		return role, nil
	}
	return "", errProxyCredentials
}

func (p *SmokescreenProvider) rolePasswordMatches(role, password string) bool {
	want, _ := p.roleUser(role).Password()
	return hmac.Equal([]byte(password), []byte(want))
}

// errProxyCredentials refuses a request whose password is not its role's secret.
var errProxyCredentials = errors.New("egress: proxy credentials do not match the role")

// proxyBasicAuth extracts the basic-auth user/pass from a CONNECT
// or HTTP-proxy request. Mirrors http.Request.BasicAuth except it
// reads Proxy-Authorization rather than Authorization (proxy auth
// uses a different header per RFC 7235).
func proxyBasicAuth(req *http.Request) (string, string, bool) {
	auth := req.Header.Get("Proxy-Authorization")
	if auth == "" {
		return "", "", false
	}
	const prefix = "Basic "
	if len(auth) < len(prefix) || !strings.EqualFold(auth[:len(prefix)], prefix) {
		return "", "", false
	}
	decoded, err := base64.StdEncoding.DecodeString(auth[len(prefix):])
	if err != nil {
		return "", "", false
	}
	cs := string(decoded)
	before, after, ok := strings.Cut(cs, ":")
	if !ok {
		return cs, "", true
	}
	return before, after, true
}

// decodeRole reverses the userinfo escaping a subprocess may leave, so
// skill%2Fgws-workspace becomes skill/gws-workspace. Unlike query unescaping it keeps a "+".
func decodeRole(s string) (string, error) {
	return url.PathUnescape(s)
}

// buildSmokescreenConfig assembles the smokescreen.Config from our
// provider state. Wires the role extractor + the atomic ACL +
// optional upstream proxy. Logger bridges to slog via a logrus
// hook so smokescreen's existing log calls land in our structured
// pipeline.
func buildSmokescreenConfig(p *SmokescreenProvider, remote bool) (*smokescreen.Config, error) {
	scfg := smokescreen.NewConfig()
	scfg.RoleFromRequest = p.roleFromRequest
	scfg.AllowMissingRole = false

	// EgressACL is an interface; wrap our atomic.Pointer so swaps
	// at runtime are picked up by the next request.
	scfg.EgressACL = &aclRouter{ptr: &p.activeACL}

	scfg.Log = logrusFromSlog(p.logger)
	scfg.UnsafeAllowPrivateRanges = p.allowPrivateRanges
	if len(p.allowRanges) > 0 {
		if err := scfg.SetAllowRanges(p.allowRanges); err != nil {
			return nil, fmt.Errorf("egress: SetAllowRanges: %w", err)
		}
	}
	// Separate address policies stop remote declarations granting access to every role.
	if remote {
		if err := scfg.SetAllowRanges(p.remoteAllowRanges); err != nil {
			return nil, fmt.Errorf("egress: remote SetAllowRanges: %w", err)
		}
	} else if err := scfg.SetDenyRanges(p.remoteAllowRanges); err != nil {
		return nil, fmt.Errorf("egress: remote SetDenyRanges: %w", err)
	}
	// DECISION: explicit denies beat UnsafeAllowPrivateRanges, so skip them when private ranges are allowed; embedded IPv4 is denied per CIDR so NAT64 to public IPv4 still works.
	if !remote && !p.allowPrivateRanges {
		if err := scfg.SetDenyRanges(DenyRanges()); err != nil {
			return nil, fmt.Errorf("egress: SetDenyRanges: %w", err)
		}
	}

	if p.upstreamProxy != nil {
		// goproxy's upstream-proxy hook works via SetUpstreamProxyAddr
		// in newer smokescreen; with v0.0.4 the wiring is via the
		// underlying http.Transport on the proxy. For now we keep
		// the upstream-proxy path as a TODO — direct egress works
		// for any deployment that doesn't sit behind a corporate
		// proxy. Wire-up lands when we add the corporate-proxy
		// integration test.
		p.logger.Warn("egress: UpstreamProxy is configured but not yet wired; direct egress will be used",
			"upstream", p.upstreamProxy.String())
	}

	// smokescreen's StartWithConfig (the public binary entrypoint)
	// initializes ConnTracker before the listener loop. We bypass
	// that path and call BuildProxy directly, so we have to install
	// the tracker ourselves — every CONNECT-mode dial dereferences
	// it via NewInstrumentedConn and panics on a nil receiver.
	scfg.ConnTracker = conntrack.NewTracker(
		scfg.IdleTimeout,
		scfg.MetricsClient.StatsdClient,
		scfg.Log,
		scfg.ShuttingDown,
	)

	return scfg, nil
}

// Select the address policy before resolution so smokescreen checks the IP it dials.
func buildSmokescreenHandler(p *SmokescreenProvider, shared, remote *smokescreen.Config) http.Handler {
	proxy := smokescreen.BuildProxy(shared)
	if remote == nil {
		return proxy
	}
	remoteProxy := smokescreen.BuildProxy(remote)
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		role, err := p.roleFromRequest(req)
		if err == nil && strings.HasPrefix(role, RemoteRolePrefix) {
			remoteProxy.ServeHTTP(w, req)
			return
		}
		proxy.ServeHTTP(w, req)
	})
}

// aclRouter satisfies smokeacl.Decider by delegating to the current
// atomic-pointer ACL. Lets us swap the live ACL without rebuilding
// the smokescreen.Config or bouncing the listener.
type aclRouter struct {
	ptr *atomic.Pointer[smokeacl.ACL]
}

func (r *aclRouter) Decide(service, host string) (smokeacl.Decision, error) {
	cur := r.ptr.Load()
	if cur == nil {
		return smokeacl.Decision{Result: smokeacl.Deny, Reason: "egress: no ACL configured"}, nil
	}
	return cur.Decide(service, host)
}

// buildSmokescreenACL turns our role rules into a smokescreen.ACL.
// Each role becomes one Rule with Policy=Enforce (deny by default,
// allow only declared globs). Permissive roles get their own Rule
// with an "*" glob — used for the fetch_url default-permissive case.
func buildSmokescreenACL(rules Rules, logger *slog.Logger) *smokeacl.ACL {
	acl := &smokeacl.ACL{
		Rules:  make(map[string]smokeacl.Rule, len(rules.Roles)),
		Logger: logrusFromSlog(logger),
	}
	for role, hosts := range rules.Roles {
		acl.Rules[role] = smokeacl.Rule{
			Project:     "lobslaw",
			Policy:      smokeacl.Enforce,
			DomainGlobs: hosts,
		}
	}
	for role := range rules.Permissive {
		// Open, not Enforce-with-a-star. smokescreen's matcher does
		// not treat a bare "*" as "everything" — an Enforce rule
		// carrying it matched no host at all, so the role documented
		// as "deliberately permissive" denied every request. fetch_url
		// therefore could not reach anything on any node that had not
		// set an explicit allowlist, and the agent reported it as an
		// external restriction rather than as our own.
		//
		// Open still refuses private addresses; that check is
		// smokescreen's, not this rule's, and is the part that
		// actually matters here.
		acl.Rules[role] = smokeacl.Rule{
			Project: "lobslaw",
			Policy:  smokeacl.Open,
		}
	}
	if len(rules.DefaultAllowedHosts) > 0 {
		acl.DefaultRule = &smokeacl.Rule{
			Project:     "lobslaw",
			Policy:      smokeacl.Enforce,
			DomainGlobs: rules.DefaultAllowedHosts,
		}
	}
	return acl
}

// DialContext opens a TCP tunnel to addr through the proxy, so a
// non-HTTP protocol is filtered by the same per-role ACL as everything
// else.
//
// The role's credentials travel on the CONNECT preamble as they do for
// buildClient, so one ACL governs the HTTP and the raw-TCP paths.
func (c *smokeClient) DialContext(ctx context.Context, addr string) (net.Conn, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", c.bindAddr)
	if err != nil {
		return nil, fmt.Errorf("egress: dial proxy: %w", err)
	}
	// A deadline on the handshake specifically: a proxy that accepts
	// the connection and then says nothing would otherwise hang the
	// caller for as long as its own timeout allows.
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	req := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: addr},
		Host:   addr,
		Header: http.Header{"Proxy-Authorization": []string{c.proxyAuth}},
	}
	if err := req.Write(conn); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("egress: write CONNECT %s: %w", addr, err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("egress: read CONNECT response for %s: %w", addr, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		// The proxy's own status is the actionable part: a refusal by
		// ACL and a proxy that is not running look identical from the
		// caller otherwise.
		return nil, fmt.Errorf("egress: proxy refused CONNECT %s for role %q: %s", addr, c.role, resp.Status)
	}
	_ = conn.SetDeadline(time.Time{})
	// Anything the reader buffered past the response header belongs to
	// the tunnel. Dropping it would corrupt the first bytes of a
	// protocol whose server speaks first — which SSH does, with its
	// version banner.
	if n := br.Buffered(); n > 0 {
		head, _ := br.Peek(n)
		return &prefixedConn{Conn: conn, head: head}, nil
	}
	return conn, nil
}

// prefixedConn replays bytes already read off the wire before handing
// over to the real connection.
type prefixedConn struct {
	net.Conn
	head []byte
}

func (p *prefixedConn) Read(b []byte) (int, error) {
	if len(p.head) > 0 {
		n := copy(b, p.head)
		p.head = p.head[n:]
		return n, nil
	}
	return p.Conn.Read(b)
}
