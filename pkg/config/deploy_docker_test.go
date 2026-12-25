package config

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"gopkg.in/yaml.v3"
)

// The shipped Docker config may admit remote anonymous REST callers only while every manifest
// that mounts it publishes the gateway port on the host's loopback.
func TestDockerManifestsKeepAnonymousRESTOnLoopback(t *testing.T) {
	t.Parallel()
	dir := filepath.Join("..", "..", "deploy", "docker")
	var shipped struct {
		Gateway struct {
			HTTPPort             int  `toml:"http_port"`
			AllowRemoteAnonymous bool `toml:"allow_remote_anonymous"`
		} `toml:"gateway"`
		Auth struct {
			RequireAuth bool `toml:"require_auth"`
		} `toml:"auth"`
	}
	if _, err := toml.DecodeFile(filepath.Join(dir, "config.toml"), &shipped); err != nil {
		t.Fatalf("decode config.toml: %v", err)
	}
	if !shipped.Gateway.AllowRemoteAnonymous || shipped.Auth.RequireAuth {
		t.Skip("the shipped config no longer relies on the port binding")
	}
	for _, manifest := range []string{"docker-compose.yml", "cluster.yml"} {
		raw, err := os.ReadFile(filepath.Join(dir, manifest))
		if err != nil {
			t.Fatalf("read %s: %v", manifest, err)
		}
		for _, problem := range exposedGatewayPorts(t, raw, strconv.Itoa(shipped.Gateway.HTTPPort)) {
			t.Errorf("%s: %s", manifest, problem)
		}
	}
}

// The check must see every TCP spelling of the gateway target, short or long syntax.
func TestExposedGatewayPorts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, ports string
		want        int
	}{
		{name: "loopback", ports: `["127.0.0.1:8443:8443"]`},
		{name: "loopback with tcp and a variable port", ports: `["127.0.0.1:${P:-8443}:8443/tcp"]`},
		{name: "ipv6 loopback", ports: `["[::1]:8443:8443"]`},
		{name: "every interface", ports: `["8443:8443"]`, want: 1},
		{name: "bare target", ports: `["8443"]`, want: 1},
		{name: "mixed with explicit tcp", ports: `["127.0.0.1:8443:8443", "9443:8443/tcp"]`, want: 1},
		{name: "explicit any address", ports: `["0.0.0.0:8443:8443"]`, want: 1},
		{name: "udp is not REST", ports: `["8443:8443/udp", "127.0.0.1:8443:8443"]`},
		{name: "other target", ports: `["7443:7443"]`, want: 1},
		{name: "long syntax open", ports: `[{target: 8443, published: "8443", protocol: tcp}]`, want: 1},
		{name: "long syntax loopback", ports: `[{target: 8443, published: "8443", host_ip: 127.0.0.1}]`},
		{name: "loopback range", ports: `["127.0.0.1:8440-8450:8440-8450"]`},
		{name: "open range beside a single loopback mapping", ports: `["127.0.0.1:8443:8443", "9440-9450:8440-8450/tcp"]`, want: 1},
		{name: "range without the target", ports: `["7440-7450:7440-7450"]`, want: 1},
		{name: "unreadable target fails", ports: `["127.0.0.1:8443:8443", "9443:${TARGET}"]`, want: 1},
		{name: "long syntax range", ports: `[{target: "8440-8450", published: "8440-8450"}]`, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := exposedGatewayPorts(t, []byte("services:\n  node:\n    ports: "+tc.ports+"\n"), "8443")
			if len(got) != tc.want {
				t.Errorf("problems = %q, want %d", got, tc.want)
			}
		})
	}
}

// exposedGatewayPorts lists each TCP publication of the gateway target that is not bound to
// loopback, or one problem when no service publishes the target at all.
func exposedGatewayPorts(t *testing.T, manifest []byte, target string) []string {
	t.Helper()
	var compose struct {
		Services map[string]struct {
			Ports []any `yaml:"ports"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(manifest, &compose); err != nil {
		t.Fatalf("parse manifest: %v", err)
	}
	var problems []string
	published := 0
	for name, svc := range compose.Services {
		for _, entry := range svc.Ports {
			host, port, protocol := publication(entry)
			if protocol != "" && protocol != "tcp" {
				continue
			}
			covers, ok := targetCovers(port, target)
			if !ok {
				problems = append(problems, fmt.Sprintf("service %s has port %v this check cannot read; extend it rather than skip the entry", name, entry))
				continue
			}
			if !covers {
				continue
			}
			published++
			if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
				problems = append(problems, fmt.Sprintf("service %s publishes the gateway as %v; with allow_remote_anonymous and no auth it must bind loopback", name, entry))
			}
		}
	}
	if published == 0 {
		problems = append(problems, "no service publishes gateway port "+target+"; update this test if the layout changed")
	}
	return problems
}

// targetCovers reports whether a container target, a port or a "low-high" range, includes port.
func targetCovers(spec, port string) (covers, ok bool) {
	want, err := strconv.Atoi(port)
	if err != nil {
		return false, false
	}
	lowText, highText, isRange := strings.Cut(spec, "-")
	low, err := strconv.Atoi(lowText)
	if err != nil {
		return false, false
	}
	high := low
	if isRange {
		if high, err = strconv.Atoi(highText); err != nil || high < low {
			return false, false
		}
	}
	return low <= want && want <= high, true
}

// publication splits a Compose port entry into host address, container port and protocol.
func publication(entry any) (host, target, protocol string) {
	if long, ok := entry.(map[string]any); ok {
		host, _ = long["host_ip"].(string)
		protocol, _ = long["protocol"].(string)
		return host, fmt.Sprint(long["target"]), strings.ToLower(protocol)
	}
	spec := fmt.Sprint(entry)
	spec, protocol, _ = strings.Cut(spec, "/")
	target = spec[strings.LastIndex(spec, ":")+1:]
	// The address leads the entry; a published port such as ${P:-8443} has colons of its own.
	if strings.HasPrefix(spec, "[") {
		host, _, _ = strings.Cut(spec[1:], "]")
	} else if first, _, ok := strings.Cut(spec, ":"); ok && net.ParseIP(first) != nil {
		host = first
	}
	return host, target, strings.ToLower(protocol)
}
