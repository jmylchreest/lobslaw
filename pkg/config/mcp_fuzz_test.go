package config

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

// minEchoLen keeps the echo check off inputs short enough to match message text by coincidence.
const minEchoLen = 8

// remoteURLSeeds are the table cases plus the shapes a hostile url takes.
var remoteURLSeeds = []string{
	"https://mcp.example.com/sse",
	"https://MCP.Example.COM./sse",
	"https://mcp.example.com..",
	"https://./sse",
	"https://mcp.example.com:8443/sse?x=1",
	"https://mcp.example.com:/sse",
	"https://mcp.example.com:99999/sse",
	"https://[2001:DB8::1]/sse",
	"https://[2001:db8::1]:8443/sse",
	"https://[fe80::1%25en0]/sse",
	"https://[::ffff:127.0.0.1]/sse",
	"https://user:hunter2@mcp.example.com/sse",
	"https://mcp.example.com@evil.test/sse",
	"https://mcp.example.com\\@evil.test/hunter2",
	"https://xn--bcher-kva.example/sse",
	"https://bücher.example/sse",
	"https://mcp%2eexample.com/sse",
	"https://%41/sse",
	"https:mcp.example.com",
	"https:///sse",
	"HTTPS://mcp.example.com/sse",
	"  https://mcp.example.com/sse  ",
	"https://mcp.example.com/a b",
	"http://localhost:8080/sse",
	"http://127.0.0.1/sse",
	"ws://mcp.example.com/sse",
	"mcp.example.com/sse",
	"//mcp.example.com/sse",
	"",
}

func FuzzParseMCPRemoteURL(f *testing.F) {
	for _, s := range remoteURLSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		u, err := ParseMCPRemoteURL(raw)
		if err != nil {
			checkRejected(t, raw, err)
			return
		}
		checkAccepted(t, raw, u)
	})
}

// checkAccepted holds an accepted url to what the ACL and the dialler both rely on.
func checkAccepted(t *testing.T, raw string, u *url.URL) {
	t.Helper()
	host := u.Hostname()
	switch {
	case u.Scheme != mcpRemoteScheme:
		t.Fatalf("%q accepted with scheme %q", raw, u.Scheme)
	case host == "":
		t.Fatalf("%q accepted with no host", raw)
	case u.User != nil:
		t.Fatalf("%q accepted with userinfo", raw)
	case strings.Contains(host, "%"):
		t.Fatalf("%q accepted with %% in host %q", raw, host)
	case host != strings.ToLower(host) || strings.HasSuffix(host, "."):
		t.Fatalf("%q accepted with unnormalised host %q", raw, host)
	}
	// Idempotent, so the host the ACL pins and the host later dialled cannot differ.
	again, err := ParseMCPRemoteURL(u.String())
	if err != nil {
		t.Fatalf("%q accepted as %q, which is then refused: %v", raw, u, err)
	}
	if again.Host != u.Host {
		t.Fatalf("%q: host %q reparses as %q", raw, u.Host, again.Host)
	}
}

// checkRejected requires a named error that does not echo a url carrying a path, query or userinfo.
func checkRejected(t *testing.T, raw string, err error) {
	t.Helper()
	if !errors.Is(err, ErrMCPInsecureURL) && !errors.Is(err, ErrMCPInvalidURL) {
		t.Fatalf("%q refused with an unnamed error: %v", raw, err)
	}
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) >= minEchoLen && strings.ContainsAny(trimmed, "@/?") && strings.Contains(err.Error(), trimmed) {
		t.Fatalf("%q: error echoes the url: %v", raw, err)
	}
}
