package egress

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"testing"
	"time"
)

var embeddedTestHosts = map[string]string{
	"nat64-private.test.": "64:ff9b::c0a8:101",
	"nat64-tailnet.test.": "64:ff9b::6440:102",
	"nat64-public.test.":  "64:ff9b::808:808",
	"6to4-private.test.":  "2002:a00:1::1",
	"6to4-public.test.":   "2002:808:808::1",
}

func TestDenyRangesCoverSharedAndEmbedded(t *testing.T) {
	t.Parallel()
	got := DenyRanges()
	for _, want := range []string{"100.64.0.0/10", "198.18.0.0/15", "0.0.0.0/8", "64:ff9b::a00:0/104", "64:ff9b::c0a8:0/112", "2002:a00::/24", "2002:c0a8::/32"} {
		if !slices.Contains(got, want) {
			t.Errorf("DenyRanges missing %s", want)
		}
	}
}

func TestEmbeddedIPv4(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ ip, want string }{
		{"64:ff9b::c0a8:101", "192.168.1.1"},
		{"64:ff9b::808:808", "8.8.8.8"},
		{"2002:a00:1::1", "10.0.0.1"},
		{"2001:db8::1", ""},
		{"::ffff:10.0.0.1", ""},
		{"10.0.0.1", ""},
	} {
		got, ok := EmbeddedIPv4(netip.MustParseAddr(tc.ip))
		if (tc.want != "") != ok || (ok && got.String() != tc.want) {
			t.Errorf("EmbeddedIPv4(%s) = %v, %v; want %q", tc.ip, got, ok, tc.want)
		}
	}
}

func TestSmokescreenSharedRangePolicy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		role     string
		host     string
		allow    []string
		private  bool
		wantCode int
	}{
		{name: "tailnet", role: "fetch_url", host: "100.100.100.100", wantCode: http.StatusProxyAuthRequired},
		{name: "tailnet artifact", role: "artifact", host: "100.64.1.2", wantCode: http.StatusProxyAuthRequired},
		{name: "this network", role: "fetch_url", host: "0.1.2.3", wantCode: http.StatusProxyAuthRequired},
		{name: "benchmark", role: "fetch_url", host: "198.18.0.1", wantCode: http.StatusProxyAuthRequired},
		{name: "nat64 private", role: "fetch_url", host: "nat64-private.test", wantCode: http.StatusProxyAuthRequired},
		{name: "nat64 tailnet", role: "artifact", host: "nat64-tailnet.test", wantCode: http.StatusProxyAuthRequired},
		{name: "6to4 private", role: "fetch_url", host: "6to4-private.test", wantCode: http.StatusProxyAuthRequired},
		{name: "nat64 public", role: "artifact", host: "nat64-public.test", wantCode: http.StatusOK},
		{name: "6to4 public", role: "fetch_url", host: "6to4-public.test", wantCode: http.StatusOK},
		{name: "private ranges allowed", role: "fetch_url", host: "100.64.1.2", private: true, wantCode: http.StatusOK},
		{name: "private ranges allowed artifact", role: "artifact", host: "100.100.100.100", private: true, wantCode: http.StatusOK},
		{name: "operator allow range", role: "fetch_url", host: "100.64.1.2", allow: []string{"100.64.0.0/10"}, wantCode: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			upstream := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, "ok")
			}))
			dial := upstream.Client().Transport.(*http.Transport).DialContext
			p := remotePolicyProvider()
			p.allowRanges = tc.allow
			p.allowPrivateRanges = tc.private
			handler := remotePolicyHandler(t, p, func(ctx context.Context, network, address string, _ time.Duration) (net.Conn, error) {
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
		})
	}
}
