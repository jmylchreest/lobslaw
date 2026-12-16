package egress

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stripe/smokescreen/pkg/smokescreen"
	"golang.org/x/net/dns/dnsmessage"
)

// TestSmokescreenAllowsDeclaredHost — a request to a host the role's
// ACL allows should reach the upstream, with the role header
// injected on the proxy CONNECT (HTTPS) or request (HTTP) hop.
func TestSmokescreenAllowsDeclaredHost(t *testing.T) {
	t.Parallel()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(upstream.Close)

	host := strings.TrimPrefix(upstream.URL, "http://")
	host = strings.SplitN(host, ":", 2)[0]

	prov, err := NewSmokescreenProvider(SmokescreenConfig{
		AllowPrivateRanges: true,
		AllowRanges:        []string{"127.0.0.0/8"},
		ACL: Rules{
			Roles: map[string][]string{"test-role": {host}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = prov.Stop(context.Background())
	})

	c := prov.For("test-role")
	resp, err := c.HTTPClient().Get(upstream.URL)
	if err != nil {
		t.Fatalf("allowed host should reach upstream: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "ok" {
		t.Errorf("body = %q", body)
	}
}

// TestSmokescreenDeniesUndeclaredHost — a host not in the role's
// ACL must be blocked at the proxy, surfaced as a non-2xx response
// or an outright connection error to the caller.
func TestSmokescreenUDSListenerCreatesSocket(t *testing.T) {
	t.Parallel()
	udsPath := filepath.Join(t.TempDir(), "egress.sock")
	prov, err := NewSmokescreenProvider(SmokescreenConfig{
		ACL:                Rules{Roles: map[string][]string{"skill/x": {"127.0.0.1"}}},
		AllowPrivateRanges: true,
		AllowRanges:        []string{"127.0.0.0/8"},
		UDSPath:            udsPath,
	})
	if err != nil {
		t.Fatalf("NewSmokescreenProvider: %v", err)
	}
	t.Cleanup(func() { _ = prov.Stop(context.Background()) })

	issued, err := url.Parse(prov.SubprocessUDSProxyURL("skill/x"))
	if err != nil || issued.Scheme != "unix" || issued.Path != udsPath {
		t.Fatalf("SubprocessUDSProxyURL = %v (err %v), want the socket %q", issued, err, udsPath)
	}
	role, secret := issued.Query().Get("role"), issued.Query().Get("secret")
	if role != "skill/x" || secret == "" {
		t.Fatalf("issued role = %q, secret = %q", role, secret)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(upstream.Close)
	viaSocket := func(password string) int {
		t.Helper()
		client := &http.Client{Transport: &http.Transport{
			Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: "uds", User: url.UserPassword(role, password)}),
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", udsPath)
			},
		}}
		resp, err := client.Get(upstream.URL)
		if err != nil {
			t.Fatalf("request through the socket: %v", err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if got := viaSocket(secret); got != http.StatusOK {
		t.Errorf("issued credentials over the socket: status %d, want 200", got)
	}
	if got := viaSocket("wrong"); got != http.StatusProxyAuthRequired {
		t.Errorf("wrong secret over the socket: status %d, want 407", got)
	}
	info, err := os.Stat(udsPath)
	if err != nil {
		t.Fatalf("UDS not created: %v", err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		t.Errorf("path %q is not a socket: mode %v", udsPath, info.Mode())
	}
	if perm := info.Mode().Perm(); perm != 0o660 {
		t.Errorf("UDS perm = %o, want 0660", perm)
	}
}

func TestSmokescreenStopRemovesUDS(t *testing.T) {
	t.Parallel()
	udsPath := filepath.Join(t.TempDir(), "egress.sock")
	prov, err := NewSmokescreenProvider(SmokescreenConfig{
		ACL:                Rules{Roles: map[string][]string{}},
		AllowPrivateRanges: true,
		UDSPath:            udsPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(udsPath); err != nil {
		t.Fatalf("UDS not created: %v", err)
	}
	if err := prov.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if _, err := os.Stat(udsPath); !os.IsNotExist(err) {
		t.Errorf("UDS should be removed after Stop, got err=%v", err)
	}
}

func TestSmokescreenDeniesUndeclaredHost(t *testing.T) {
	t.Parallel()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(upstream.Close)

	prov, err := NewSmokescreenProvider(SmokescreenConfig{
		AllowPrivateRanges: true,
		AllowRanges:        []string{"127.0.0.0/8"},
		ACL: Rules{
			Roles: map[string][]string{"test-role": {"only-this-host.example.com"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = prov.Stop(context.Background()) })

	c := prov.For("test-role")
	c.HTTPClient().Timeout = 2 * time.Second
	resp, err := c.HTTPClient().Get(upstream.URL)
	if err != nil {
		// connection refused or proxy error — acceptable; the
		// proxy denied so the test passes.
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusOK {
		t.Errorf("expected proxy to deny; got 200 from upstream")
	}
}

// TestSmokescreenSetACLHotReload — replacing the ACL at runtime
// affects subsequent requests. Existing in-flight requests are
// out of scope for this test.
func TestSmokescreenSetACLHotReload(t *testing.T) {
	t.Parallel()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(upstream.Close)

	host := strings.TrimPrefix(upstream.URL, "http://")
	host = strings.SplitN(host, ":", 2)[0]

	prov, err := NewSmokescreenProvider(SmokescreenConfig{
		AllowPrivateRanges: true,
		AllowRanges:        []string{"127.0.0.0/8"},
		ACL:                Rules{Roles: map[string][]string{"test-role": {"other-host.example.com"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = prov.Stop(context.Background()) })

	c := prov.For("test-role")
	c.HTTPClient().Timeout = 2 * time.Second

	// First call: should be denied (upstream not in ACL). Either a
	// transport error or a non-2xx is acceptable, so the result is
	// deliberately unasserted — the call is here for its side effect
	// of exercising the pre-reload ACL path.
	if resp, err := c.HTTPClient().Get(upstream.URL); err == nil {
		_ = resp.Body.Close()
	}

	// Hot-reload: now allow the upstream
	prov.SetACL(Rules{Roles: map[string][]string{"test-role": {host}}})

	resp, err := c.HTTPClient().Get(upstream.URL)
	if err != nil {
		t.Fatalf("after hot-reload, allowed host should reach upstream: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
}

// TestSmokescreenRefusesNonLoopbackBind — operators who try to bind
// the proxy on a routable interface get rejected at construction.
func TestSmokescreenRefusesNonLoopbackBind(t *testing.T) {
	t.Parallel()
	_, err := NewSmokescreenProvider(SmokescreenConfig{
		BindAddr: "0.0.0.0:0",
	})
	if err == nil {
		t.Error("expected error binding to non-loopback")
	}
}

// A refused HTTPS tunnel is typed for errors.Is, and keeps the text compute and embedder match on.
func TestSmokescreenRefusedTunnelIsTyped(t *testing.T) {
	t.Parallel()
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(upstream.Close)
	prov, err := NewSmokescreenProvider(SmokescreenConfig{
		AllowPrivateRanges: true,
		AllowRanges:        []string{"127.0.0.0/8"},
		ACL:                Rules{Roles: map[string][]string{"test-role": {"only-this-host.example.com"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = prov.Stop(context.Background()) })

	resp, err := prov.For("test-role").HTTPClient().Get(upstream.URL)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("the proxy tunnelled to a host outside the role's ACL")
	}
	if !errors.Is(err, ErrProxyRefused) {
		t.Errorf("err = %v; want ErrProxyRefused", err)
	}
	if !strings.Contains(err.Error(), "rejected by proxy") {
		t.Errorf("err = %v; lost the text callers match on", err)
	}
}

// A header timeout would cut off a non-streamed LLM reply, silent until generation ends.
func TestBuildClientTransportTuning(t *testing.T) {
	t.Parallel()
	p := &SmokescreenProvider{proxyURL: &url.URL{Scheme: "http", Host: "127.0.0.1:1"}}
	tr := p.buildClient("llm").Transport.(*http.Transport)
	if tr.MaxIdleConnsPerHost != proxyMaxIdleConnsPerHost {
		t.Errorf("MaxIdleConnsPerHost = %d, want %d", tr.MaxIdleConnsPerHost, proxyMaxIdleConnsPerHost)
	}
	if tr.TLSHandshakeTimeout != proxyTLSHandshakeTimeout {
		t.Errorf("TLSHandshakeTimeout = %v, want %v", tr.TLSHandshakeTimeout, proxyTLSHandshakeTimeout)
	}
	if tr.ResponseHeaderTimeout != 0 {
		t.Errorf("ResponseHeaderTimeout = %v; it would cap every caller's own deadline", tr.ResponseHeaderTimeout)
	}
}

func TestTypeProxyRefusal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status string
		code   int
		want   string
	}{
		{"200 Connection established", http.StatusOK, ""},
		{"407 Request rejected by proxy", http.StatusProxyAuthRequired, "Request rejected by proxy"},
		{"502", http.StatusBadGateway, "unknown status code"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			t.Parallel()
			err := typeProxyRefusal(t.Context(), nil, nil, &http.Response{Status: tc.status, StatusCode: tc.code})
			if tc.want == "" {
				if err != nil {
					t.Fatalf("an accepted tunnel was refused: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrProxyRefused) || err.Error() != tc.want {
				t.Fatalf("err = %v; want %q matching ErrProxyRefused", err, tc.want)
			}
		})
	}
}

func TestSmokescreenRemoteAddressPolicy(t *testing.T) {
	t.Parallel()
	hosts := []string{"127.0.0.1", "attacker.test", "attacker-v6.test", "attacker-mapped.test", "localhost", "93.184.216.34", "10.0.0.1"}
	for _, role := range []string{"fetch_url", "artifact", "llm", "skill/test", "mcp/test", "oauth/test", "unknown"} {
		for _, host := range hosts {
			for _, port := range []string{"22", "80", "443", "8123", "65535"} {
				t.Run(role+"/"+net.JoinHostPort(host, port), func(t *testing.T) {
					p := remotePolicyProvider()
					handler := remotePolicyHandler(t, p, func(context.Context, string, string, time.Duration) (net.Conn, error) {
						t.Error("a non-remote role reached the dialler")
						return nil, errors.New("unexpected dial")
					})
					req := httptest.NewRequest(http.MethodGet, "http://"+net.JoinHostPort(host, port), nil)
					authenticate(req, p, role)
					recorder := httptest.NewRecorder()
					handler.ServeHTTP(recorder, req)
					if recorder.Code != http.StatusProxyAuthRequired {
						t.Fatalf("status = %d, want address refusal: %s", recorder.Code, recorder.Body)
					}
				})
			}
		}
	}
}

func TestSmokescreenRemoteAddressPolicyAllowsScopedAccess(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		role     string
		host     string
		global   bool
		private  bool
		wantCode int
	}{
		{name: "remote IP", role: "remote/dev", host: "127.0.0.1", wantCode: http.StatusOK},
		{name: "remote DNS", role: "remote/dev", host: "localhost", wantCode: http.StatusOK},
		{name: "remote IPv6", role: "remote/dev", host: "attacker-v6.test", wantCode: http.StatusOK},
		{name: "remote public IP", role: "remote/dev", host: "93.184.216.34", wantCode: http.StatusOK},
		{name: "remote outside host ACL", role: "remote/dev", host: "10.0.0.1", wantCode: http.StatusProxyAuthRequired},
		{name: "undeclared remote", role: "remote/missing", host: "127.0.0.1", wantCode: http.StatusProxyAuthRequired},
		{name: "ordinary public IP", role: "fetch_url", host: "93.184.216.35", wantCode: http.StatusOK},
		{name: "private override keeps remote isolation", role: "fetch_url", host: "10.0.0.1", private: true, wantCode: http.StatusProxyAuthRequired},
		{name: "global fetch allowance", role: "fetch_url", host: "localhost", global: true, wantCode: http.StatusOK},
		{name: "global other role allowance", role: "llm", host: "127.0.0.1", global: true, wantCode: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			upstream := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, "remote service")
			}))
			dial := upstream.Client().Transport.(*http.Transport).DialContext
			p := remotePolicyProvider()
			p.allowPrivateRanges = tc.private
			if tc.global {
				p.allowRanges = []string{"127.0.0.0/8", "::1/128"}
			}
			var dials atomic.Int32
			handler := remotePolicyHandler(t, p, func(ctx context.Context, network, address string, _ time.Duration) (net.Conn, error) {
				dials.Add(1)
				return dial(ctx, network, address)
			})
			req := httptest.NewRequest(http.MethodGet, "http://"+net.JoinHostPort(tc.host, "8123"), nil)
			authenticate(req, p, tc.role)
			req.Close = true
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)
			if recorder.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d: %s", recorder.Code, tc.wantCode, recorder.Body)
			}
			wantDials := int32(0)
			if tc.wantCode == http.StatusOK {
				wantDials = 1
				if recorder.Body.String() != "remote service" {
					t.Errorf("body = %q", recorder.Body)
				}
			}
			if got := dials.Load(); got != wantDials {
				t.Errorf("dials = %d, want %d", got, wantDials)
			}
		})
	}
}

func TestSmokescreenRemoteAddressPolicyRejectsInvalidRanges(t *testing.T) {
	t.Parallel()
	for _, remote := range []bool{false, true} {
		t.Run(strconv.FormatBool(remote), func(t *testing.T) {
			t.Parallel()
			p := remotePolicyProvider()
			p.remoteAllowRanges = []string{"invalid"}
			if _, err := buildSmokescreenConfig(p, remote); err == nil {
				t.Fatal("invalid remote range was accepted")
			}
		})
	}
}

func TestSmokescreenRemoteCONNECT(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		role     string
		host     string
		wantCode int
	}{
		{name: "remote tunnel", role: "remote/dev", host: "127.0.0.1", wantCode: http.StatusOK},
		{name: "remote DNS tunnel", role: "remote/dev", host: "localhost", wantCode: http.StatusOK},
		{name: "fetch IP tunnel", role: "fetch_url", host: "127.0.0.1", wantCode: http.StatusProxyAuthRequired},
		{name: "fetch attacker DNS tunnel", role: "fetch_url", host: "attacker.test", wantCode: http.StatusProxyAuthRequired},
		{name: "other role tunnel", role: "llm", host: "attacker.test", wantCode: http.StatusProxyAuthRequired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			upstream := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, "tunnel data")
			}))
			dial := upstream.Client().Transport.(*http.Transport).DialContext
			p := remotePolicyProvider()
			handler := remotePolicyHandler(t, p, func(ctx context.Context, network, address string, _ time.Duration) (net.Conn, error) {
				return dial(ctx, network, address)
			})
			proxy := httptest.NewTestServer(t, handler)
			proxyDial := proxy.Client().Transport.(*http.Transport).DialContext
			conn, err := proxyDial(t.Context(), "tcp", "proxy")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			address := net.JoinHostPort(tc.host, "22")
			req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: address}, Host: address, Header: http.Header{}}
			secret, _ := p.roleUser(tc.role).Password()
			req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(url.PathEscape(tc.role)+":"+secret)))
			if err := req.Write(conn); err != nil {
				t.Fatal(err)
			}
			reader := bufio.NewReader(conn)
			resp, err := http.ReadResponse(reader, req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != tc.wantCode {
				t.Fatalf("CONNECT status = %d, want %d", resp.StatusCode, tc.wantCode)
			}
			if tc.wantCode != http.StatusOK {
				return
			}
			if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: remote\r\nConnection: close\r\n\r\n"); err != nil {
				t.Fatal(err)
			}
			reply, err := http.ReadResponse(reader, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = reply.Body.Close() }()
			body, err := io.ReadAll(io.LimitReader(reply.Body, 1024))
			if err != nil {
				t.Fatal(err)
			}
			if string(body) != "tunnel data" {
				t.Errorf("tunnel body = %q", body)
			}
		})
	}
}

func remotePolicyProvider() *SmokescreenProvider {
	logger := slog.New(slog.DiscardHandler)
	hosts := []string{"127.0.0.1", "attacker.test", "attacker-v6.test", "attacker-mapped.test", "localhost", "93.184.216.34", "10.0.0.1"}
	p := &SmokescreenProvider{
		logger:            logger,
		remoteAllowRanges: []string{"127.0.0.1/32", "::1/128", "93.184.216.34/32", "10.0.0.0/24"},
	}
	p.activeACL.Store(buildSmokescreenACL(Rules{
		Roles: map[string][]string{
			"remote/dev": {"127.0.0.1", "localhost", "attacker-v6.test", "93.184.216.34"},
			"llm":        hosts, "skill/test": hosts, "mcp/test": hosts, "oauth/test": hosts,
		},
		Permissive: map[string]bool{"fetch_url": true, "artifact": true},
	}, logger))
	return p
}

func remotePolicyHandler(t *testing.T, p *SmokescreenProvider, dial func(context.Context, string, string, time.Duration) (net.Conn, error)) http.Handler {
	t.Helper()
	configs := [2]*smokescreen.Config{}
	for i := range configs {
		cfg, err := buildSmokescreenConfig(p, i == 1)
		if err != nil {
			t.Fatal(err)
		}
		cfg.ProxyDialTimeout = dial
		cfg.Resolver = remotePolicyResolver(t)
		configs[i] = cfg
	}
	return buildSmokescreenHandler(p, configs[0], configs[1])
}

func remotePolicyResolver(t *testing.T) *net.Resolver {
	t.Helper()
	return &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer func() { _ = server.Close() }()
			var size [2]byte
			if _, err := io.ReadFull(server, size[:]); err != nil {
				t.Error(err)
				return
			}
			data := make([]byte, binary.BigEndian.Uint16(size[:]))
			if _, err := io.ReadFull(server, data); err != nil {
				t.Error(err)
				return
			}
			var msg dnsmessage.Message
			if err := msg.Unpack(data); err != nil {
				t.Error(err)
				return
			}
			question := msg.Questions[0]
			msg.Response = true
			msg.RecursionAvailable = true
			msg.Additionals = nil
			header := dnsmessage.ResourceHeader{Name: question.Name, Type: question.Type, Class: dnsmessage.ClassINET}
			switch {
			case question.Name.String() == "attacker.test." && question.Type == dnsmessage.TypeA:
				msg.Answers = []dnsmessage.Resource{{Header: header, Body: &dnsmessage.AResource{A: [4]byte{127, 0, 0, 1}}}}
			case question.Name.String() == "attacker-v6.test." && question.Type == dnsmessage.TypeAAAA:
				msg.Answers = []dnsmessage.Resource{{Header: header, Body: &dnsmessage.AAAAResource{AAAA: [16]byte{15: 1}}}}
			case question.Name.String() == "attacker-mapped.test." && question.Type == dnsmessage.TypeAAAA:
				ip := [16]byte{10: 0xff, 11: 0xff, 12: 127, 15: 1}
				msg.Answers = []dnsmessage.Resource{{Header: header, Body: &dnsmessage.AAAAResource{AAAA: ip}}}
			default:
				if ip, ok := embeddedTestHosts[question.Name.String()]; ok && question.Type == dnsmessage.TypeAAAA {
					msg.Answers = []dnsmessage.Resource{{Header: header, Body: &dnsmessage.AAAAResource{AAAA: netip.MustParseAddr(ip).As16()}}}
				}
			}
			data, err := msg.Pack()
			if err != nil {
				t.Error(err)
				return
			}
			binary.BigEndian.PutUint16(size[:], uint16(len(data)))
			if _, err := server.Write(append(size[:], data...)); err != nil {
				t.Error(err)
			}
		}()
		return client, nil
	}}
}

// authenticate adds the Proxy-Authorization credentials p issues for role.
func authenticate(req *http.Request, p *SmokescreenProvider, role string) {
	req.Header.Set("Proxy-Authorization", p.smokeClient(nil, role).proxyAuth)
}

func TestSmokescreenRefusesClaimedRoles(t *testing.T) {
	t.Parallel()
	p := remotePolicyProvider()
	p.roleKey = []byte("test role key")
	other := remotePolicyProvider()
	other.roleKey = []byte("another provider")
	skill := p.roleUser("skill/test")
	skillSecret, _ := skill.Password()
	basic := func(user, password string) string {
		return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
	}
	for _, tc := range []struct {
		name, role, header, value string
	}{
		{name: "role header without credentials", role: "fetch_url", header: "X-Lobslaw-Role", value: "fetch_url"},
		{name: "role without a secret", role: "fetch_url", header: "Proxy-Authorization", value: basic("fetch_url", "")},
		{name: "old placeholder password", role: "fetch_url", header: "Proxy-Authorization", value: basic("fetch_url", "_")},
		{name: "another role's secret", role: "fetch_url", header: "Proxy-Authorization", value: basic("fetch_url", skillSecret)},
		{name: "remote role with a skill's secret", role: "remote/dev", header: "Proxy-Authorization", value: basic("remote/dev", skillSecret)},
		{name: "another provider's secret", role: "fetch_url", header: "Proxy-Authorization", value: other.smokeClient(nil, "fetch_url").proxyAuth},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			handler := remotePolicyHandler(t, p, func(context.Context, string, string, time.Duration) (net.Conn, error) {
				t.Error("a request with claimed credentials reached the dialler")
				return nil, errors.New("unexpected dial")
			})
			req := httptest.NewRequest(http.MethodGet, "http://93.184.216.34:8123", nil)
			req.Header.Set(tc.header, tc.value)
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)
			if recorder.Code != http.StatusProxyAuthRequired {
				t.Fatalf("status = %d, want refusal: %s", recorder.Code, recorder.Body)
			}
		})
	}
}

func TestSmokescreenAcceptsIssuedSubprocessCredentials(t *testing.T) {
	t.Parallel()
	p := remotePolicyProvider()
	p.proxyURL = &url.URL{Scheme: "http", Host: "127.0.0.1:1"}
	p.roleKey = []byte("test role key")
	proxy, err := url.Parse(p.SubprocessProxyURL("skill/test"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(proxy.String(), "skill%2Ftest:") {
		t.Fatalf("SubprocessProxyURL = %q, want an escaped role", proxy)
	}
	password, _ := proxy.User.Password()
	for _, user := range []string{"skill/test", "skill%2Ftest"} {
		req := httptest.NewRequest(http.MethodGet, "http://example.test", nil)
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user+":"+password)))
		if role, err := p.roleFromRequest(req); err != nil || role != "skill/test" {
			t.Errorf("user %q: role = %q, err = %v", user, role, err)
		}
	}
}

func TestSmokescreenAcceptsARoleWithALiteralPercentEscape(t *testing.T) {
	t.Parallel()
	p := remotePolicyProvider()
	p.proxyURL = &url.URL{Scheme: "http", Host: "127.0.0.1:1"}
	p.roleKey = []byte("test role key")
	const role = "skill/report%20daily"
	proxy, err := url.Parse(p.SubprocessProxyURL(role))
	if err != nil {
		t.Fatal(err)
	}
	password, _ := proxy.User.Password()
	req := httptest.NewRequest(http.MethodGet, "http://example.test", nil)
	req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(proxy.User.Username()+":"+password)))
	if got, err := p.roleFromRequest(req); err != nil || got != role {
		t.Fatalf("role = %q, err = %v, want %q", got, err, role)
	}
}
