package config

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"syscall"
	"testing"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestMCPURLAndCommandIsANamedConfigError(t *testing.T) {
	t.Parallel()
	path := writeTempConfig(t, `
[mcp]
allow_remote = true

[mcp.servers.weather]
url     = "https://mcp.example.com/sse"
command = "uvx"
`)
	_, err := Load(LoadOptions{Path: path, SkipEnv: true})
	if !errors.Is(err, ErrMCPTransportConflict) || !errors.Is(err, types.ErrInvalidConfig) {
		t.Fatalf("err = %v; want ErrMCPTransportConflict as an invalid config", err)
	}
	if !strings.Contains(err.Error(), "weather") {
		t.Errorf("err = %v; want it to name the server", err)
	}
}

func TestMCPRemoteServerFailsBootWithoutAllowRemote(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		toml    string
		wantErr error
	}{
		{"unset", "[mcp.servers.weather]\nurl = \"https://mcp.example.com/sse\"\n", ErrMCPRemoteDisabled},
		{"false", "[mcp]\nallow_remote = false\n[mcp.servers.weather]\nurl = \"https://mcp.example.com/sse\"\n", ErrMCPRemoteDisabled},
		{"true", "[mcp]\nallow_remote = true\n[mcp.servers.weather]\nurl = \"https://mcp.example.com/sse\"\n", nil},
		{"disabled entry starts nothing", "[mcp.servers.weather]\nurl = \"https://mcp.example.com/sse\"\ndisabled = true\n", nil},
		{"stdio needs no flag", "[mcp.servers.gmail]\ncommand = \"uvx\"\n", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := Load(LoadOptions{Path: writeTempConfig(t, tc.toml), SkipEnv: true})
			if !errors.Is(err, tc.wantErr) || (tc.wantErr == nil) != (err == nil) {
				t.Fatalf("err = %v; want %v", err, tc.wantErr)
			}
			if tc.wantErr != nil && !strings.Contains(err.Error(), "allow_remote") {
				t.Errorf("err = %v; want it to name the flag", err)
			}
		})
	}
}

// Not parallel: t.Setenv. An env-supplied url is config like any other and meets the same gate.
func TestMCPEnvOverrideCannotBypassAllowRemote(t *testing.T) {
	t.Setenv("LOBSLAW__MCP__SERVERS__WEATHER__URL", "https://mcp.example.com/sse")
	_, err := Load(LoadOptions{Path: writeTempConfig(t, "")})
	if !errors.Is(err, ErrMCPRemoteDisabled) {
		t.Fatalf("err = %v; an env url went remote without allow_remote", err)
	}

	t.Setenv("LOBSLAW__MCP__ALLOW_REMOTE", "true")
	cfg, err := Load(LoadOptions{Path: writeTempConfig(t, "")})
	if err != nil {
		t.Fatalf("operator opt-in via env refused: %v", err)
	}
	if !cfg.MCP.AllowRemote || cfg.MCP.Servers["weather"].Transport() != MCPTransportSSE {
		t.Errorf("mcp = %+v", cfg.MCP)
	}
}

func TestMCPPlaintextURLIsRefusedIncludingLoopback(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		"http://mcp.example.com/sse",
		"HTTP://mcp.example.com/sse",
		"http://localhost:8080/sse",
		"http://127.0.0.1/sse",
		"http://[::1]:9000/sse",
		"ws://mcp.example.com/sse",
		"mcp.example.com/sse",
	} {
		t.Run(raw, func(t *testing.T) {
			t.Parallel()
			if _, err := ParseMCPRemoteURL(raw); !errors.Is(err, ErrMCPInsecureURL) {
				t.Errorf("ParseMCPRemoteURL err = %v; want ErrMCPInsecureURL", err)
			}
			if err := (MCPServerConfig{URL: raw}).Validate(true); !errors.Is(err, ErrMCPInsecureURL) {
				t.Errorf("Validate err = %v; want ErrMCPInsecureURL", err)
			}
		})
	}
}

func TestParseMCPRemoteURL(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, raw, wantURL, wantHost string
		wantErr                      error
	}{
		{name: "host is normalised", raw: "https://MCP.Example.COM./sse", wantURL: "https://mcp.example.com/sse", wantHost: "mcp.example.com"},
		{name: "port kept", raw: "https://mcp.example.com:8443/sse?x=1", wantURL: "https://mcp.example.com:8443/sse?x=1", wantHost: "mcp.example.com"},
		{name: "ipv6 bracketed", raw: "https://[2001:DB8::1]/sse", wantURL: "https://[2001:db8::1]/sse", wantHost: "2001:db8::1"},
		{name: "userinfo", raw: "https://user:hunter2@mcp.example.com/sse", wantErr: ErrMCPInvalidURL},
		{name: "userinfo hiding the real host", raw: "https://mcp.example.com@evil.test/sse", wantErr: ErrMCPInvalidURL},
		{name: "ipv6 zone", raw: "https://[fe80::1%25en0]/sse", wantErr: ErrMCPInvalidURL},
		{name: "no host", raw: "https:///sse", wantErr: ErrMCPInvalidURL},
		{name: "opaque", raw: "https:mcp.example.com", wantErr: ErrMCPInvalidURL},
		{name: "unparseable", raw: "https://mcp.example.com\\@evil.test/hunter2", wantErr: ErrMCPInvalidURL},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u, err := ParseMCPRemoteURL(tc.raw)
			if !errors.Is(err, tc.wantErr) || (tc.wantErr == nil) != (err == nil) {
				t.Fatalf("err = %v; want %v", err, tc.wantErr)
			}
			if err != nil {
				if strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "evil") {
					t.Errorf("err echoes the url: %v", err)
				}
				return
			}
			if u.String() != tc.wantURL || u.Hostname() != tc.wantHost {
				t.Errorf("got %s (host %s); want %s (host %s)", u, u.Hostname(), tc.wantURL, tc.wantHost)
			}
		})
	}
}

func TestMCPServerShapeRules(t *testing.T) {
	t.Parallel()
	const remote = "https://mcp.example.com/sse"
	cases := []struct {
		name    string
		cfg     MCPServerConfig
		wantErr error
		want    string
	}{
		{name: "neither", cfg: MCPServerConfig{}, wantErr: ErrMCPNoTransport},
		{name: "remote with install", cfg: MCPServerConfig{URL: remote, Install: []string{"uv", "tool"}}, want: "spawns nothing"},
		{name: "remote with env", cfg: MCPServerConfig{URL: remote, Env: map[string]string{"A": "b"}}, want: "takes headers"},
		{name: "remote with networks", cfg: MCPServerConfig{URL: remote, Networks: []string{"x.test"}}, want: "its allowlist"},
		{name: "remote with network isolation", cfg: MCPServerConfig{URL: remote, NetworkIsolation: true}, want: "network_isolation is for a stdio server"},
		{name: "isolated stdio", cfg: MCPServerConfig{Command: "uvx", Networks: []string{"api.example.test"}, NetworkIsolation: true}},
		{name: "stdio with headers", cfg: MCPServerConfig{Command: "uvx", Headers: map[string]string{"A": "b"}}, want: "takes env"},
		{name: "bearer and header", cfg: MCPServerConfig{URL: remote, BearerToken: "env:T", Headers: map[string]string{"Authorization": "Basic x"}}, want: "keep one"},
		{name: "bearer and secret header", cfg: MCPServerConfig{URL: remote, BearerToken: "env:T", SecretHeaders: map[string]string{"authorization": "env:O"}}, want: "keep one"},
		{name: "trust tier out of range", cfg: MCPServerConfig{Command: "uvx", TrustTier: types.MaxTrustTier + 1}, want: "out of range"},
		{name: "remote", cfg: MCPServerConfig{URL: remote, SecretHeaders: map[string]string{"Authorization": "env:TOKEN"}, TrustTier: types.TrustPrivate}},
		{name: "stdio", cfg: MCPServerConfig{Command: "uvx", Args: []string{"server"}, Networks: []string{"api.example.test"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := tc.cfg.Validate(true)
			switch {
			case tc.wantErr == nil && tc.want == "":
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
			case tc.wantErr != nil && !errors.Is(err, tc.wantErr):
				t.Fatalf("err = %v; want %v", err, tc.wantErr)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("err = %v; want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestMCPTrustTierDefaultsToPublic(t *testing.T) {
	t.Parallel()
	if got := EffectiveMCPTrustTier(types.TrustUnset); got != types.TrustPublic {
		t.Errorf("undeclared tier = %v; want public", got)
	}
	if got := EffectiveMCPTrustTier(types.TrustLocal); got != types.TrustLocal {
		t.Errorf("declared tier = %v; want local", got)
	}
	cfg, err := Load(LoadOptions{Path: writeTempConfig(t, "[mcp.servers.gmail]\ncommand = \"uvx\"\ntrust_tier = \"private\"\n"), SkipEnv: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := EffectiveMCPTrustTier(cfg.MCP.Servers["gmail"].TrustTier); got != types.TrustPrivate {
		t.Errorf("trust_tier from toml = %v; want private", got)
	}
}

// Only causes known to hold no url survive; anything else, such as a malformed Location, is withheld.
func TestRedactURLErrorKeepsOnlyURLFreeCauses(t *testing.T) {
	t.Parallel()
	const secret = "s3cr3t"
	keyed := "https://mcp.example.com/" + secret + "/sse?token=" + secret
	errOwn := errors.New("mcp: caller's own refusal")
	for _, tc := range []struct {
		name  string
		cause error
		keep  error
	}{
		{"deadline", context.DeadlineExceeded, context.DeadlineExceeded},
		{"canceled", context.Canceled, context.Canceled},
		{"eof", io.ErrUnexpectedEOF, io.ErrUnexpectedEOF},
		{"dial", &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}, syscall.ECONNREFUSED},
		{"cert", &tls.CertificateVerificationError{Err: errors.New("unknown authority")}, nil},
		{"caller sentinel", fmt.Errorf("%w: redirect to http", errOwn), errOwn},
		{"bad location", fmt.Errorf("failed to parse Location header %q: invalid escape", keyed), ErrURLDetailWithheld},
		{"nested url error", &url.Error{Op: "Get", URL: keyed, Err: io.EOF}, ErrURLDetailWithheld},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := RedactURLError(&url.Error{Op: "Get", URL: keyed, Err: tc.cause}, errOwn)
			if strings.Contains(got.Error(), secret) {
				t.Fatalf("redacted error echoes the url: %v", got)
			}
			if tc.keep == nil {
				tc.keep = tc.cause
			}
			if !errors.Is(got, tc.keep) {
				t.Fatalf("err = %v; want it to match %v", got, tc.keep)
			}
		})
	}
}

func TestMCPNetworkIsolationLoadsFromTOML(t *testing.T) {
	t.Parallel()
	cfg, err := Load(LoadOptions{Path: writeTempConfig(t, "[mcp.servers.gmail]\ncommand = \"uvx\"\nnetwork_isolation = true\n"), SkipEnv: true})
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.MCP.Servers["gmail"].NetworkIsolation {
		t.Error("network_isolation did not load")
	}
}

func TestToolCatalogConfig(t *testing.T) {
	cfg, err := Load(LoadOptions{Path: writeTempConfig(t, `
[compute]
builtin_hot_tools = []
[mcp.servers.inventory]
command = "inventory-mcp"
catalog = "dispatcher"
[mcp.servers.weather]
command = "weather-mcp"
`), SkipEnv: true})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Compute.BuiltinHotTools == nil || len(*cfg.Compute.BuiltinHotTools) != 0 ||
		cfg.MCP.Servers["inventory"].Catalog != MCPCatalogDispatcher || cfg.MCP.Servers["weather"].Catalog != "" {
		t.Fatalf("builtin hot tools = %v, MCP servers = %+v", cfg.Compute.BuiltinHotTools, cfg.MCP.Servers)
	}
	flat, err := Load(LoadOptions{Path: writeTempConfig(t, ""), SkipEnv: true})
	if err != nil || flat.Compute.BuiltinHotTools != nil {
		t.Fatalf("default hot tools = %v, err = %v", flat.Compute.BuiltinHotTools, err)
	}
	if err := (MCPServerConfig{Command: "inventory-mcp", Catalog: "typo"}).Validate(false); err == nil || !strings.Contains(err.Error(), "catalog") {
		t.Fatalf("unexpected error for invalid catalogue: %v", err)
	}
}
