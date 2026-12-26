package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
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
			AnonymousRESTScope   string `toml:"anonymous_rest_scope"`
			UnknownUserScope     string `toml:"unknown_user_scope"`
			HTTPPort             int    `toml:"http_port"`
			AllowRemoteAnonymous bool   `toml:"allow_remote_anonymous"`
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
	if strings.TrimSpace(shipped.Gateway.AnonymousRESTScope) == "" || shipped.Gateway.UnknownUserScope != "" {
		t.Fatal("Docker quick start has a strict scope but no authentication")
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

// Only the literal shapes the manifests use are read; anything else fails rather than being interpreted.
func TestExposedGatewayPorts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, ports string
		want        int
	}{
		{name: "shipped loopback", ports: `["127.0.0.1:${LOBSLAW_GATEWAY_PORT:-8443}:8443", "${LOBSLAW_CLUSTER_PORT:-7443}:7443"]`},
		{name: "literal loopback", ports: `["127.0.0.1:8443:8443"]`},
		{name: "every interface", ports: `["${LOBSLAW_GATEWAY_PORT:-8443}:8443"]`, want: 1},
		{name: "another address is refused", ports: `["0.0.0.0:8443:8443"]`, want: 2},
		{name: "published twice", ports: `["127.0.0.1:8443:8443", "127.0.0.1:9443:8443"]`, want: 1},
		{name: "not published", ports: `["7443:7443"]`, want: 1},
		{name: "protocol suffix is refused", ports: `["127.0.0.1:8443:8443", "9443:8443/tcp"]`, want: 1},
		{name: "interpolated protocol is refused", ports: `["127.0.0.1:8443:8443/${PORT_PROTOCOL:-tcp}"]`, want: 2},
		{name: "range is refused", ports: `["127.0.0.1:8443:8443", "9440-9450:8440-8450"]`, want: 1},
		{name: "zero-padded target alone is refused", ports: `["127.0.0.1:8443:08443"]`, want: 2},
		{name: "zero-padded target beside the canonical one is refused", ports: `["127.0.0.1:8443:8443", "127.0.0.1:9443:08443"]`, want: 1},
		{name: "zero-padded published port is refused", ports: `["127.0.0.1:${LOBSLAW_GATEWAY_PORT:-08443}:8443"]`, want: 2},
		{name: "long syntax is refused", ports: `["127.0.0.1:8443:8443", {target: 8443, published: "9443"}]`, want: 1},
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

// portEntry is every shape the shipped manifests use: an optional loopback address, a literal or
// defaulted published port and a literal target, all canonical decimals so equal ports compare equal.
var portEntry = regexp.MustCompile(`^(127\.0\.0\.1:)?(?:[1-9]\d*|\$\{[A-Z_]+:-[1-9]\d*\}):([1-9]\d*)$`)

// exposedGatewayPorts reports unreadable port entries, a gateway publication off loopback, and a
// manifest that does not publish the gateway exactly once.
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
			spec, _ := entry.(string)
			match := portEntry.FindStringSubmatch(spec)
			if match == nil {
				problems = append(problems, fmt.Sprintf("service %s has port %v in a form this check does not read; use [127.0.0.1:]PUBLISHED:TARGET", name, entry))
				continue
			}
			if match[2] != target {
				continue
			}
			published++
			if match[1] == "" {
				problems = append(problems, fmt.Sprintf("service %s publishes the gateway as %q; with allow_remote_anonymous and no auth it must bind 127.0.0.1", name, spec))
			}
		}
	}
	if published != 1 {
		problems = append(problems, fmt.Sprintf("the gateway port %s is published %d times; expected exactly once, on 127.0.0.1", target, published))
	}
	return problems
}
