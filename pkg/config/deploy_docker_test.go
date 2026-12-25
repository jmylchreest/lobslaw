package config

import (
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
	gateway := ":" + strconv.Itoa(shipped.Gateway.HTTPPort)
	for _, manifest := range []string{"docker-compose.yml", "cluster.yml"} {
		raw, err := os.ReadFile(filepath.Join(dir, manifest))
		if err != nil {
			t.Fatalf("read %s: %v", manifest, err)
		}
		var compose struct {
			Services map[string]struct {
				Ports []string `yaml:"ports"`
			} `yaml:"services"`
		}
		if err := yaml.Unmarshal(raw, &compose); err != nil {
			t.Fatalf("parse %s: %v", manifest, err)
		}
		published := 0
		for name, svc := range compose.Services {
			for _, port := range svc.Ports {
				if !strings.HasSuffix(port, gateway) {
					continue
				}
				published++
				if !strings.HasPrefix(port, "127.0.0.1:") {
					t.Errorf("%s service %s publishes the gateway as %q; with allow_remote_anonymous and no auth it must bind 127.0.0.1", manifest, name, port)
				}
			}
		}
		if published == 0 {
			t.Errorf("%s publishes no gateway port %s; update this test if the layout changed", manifest, gateway)
		}
	}
}
