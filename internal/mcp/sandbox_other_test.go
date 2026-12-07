//go:build !linux

package mcp

import (
	"errors"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/sandbox"
)

// Off Linux a server starts unconfined with one WARN, as debug_sandbox's
// sandbox_mode = none says, unless it asked for isolation.
func TestNoSandboxPlatformStartsServersUnconfined(t *testing.T) {
	l, logs := loggingLoader(t, LoaderConfig{})
	runFixture(t, l, fixtureServer("echo x"))
	if err := l.reconnect(t.Context(), "fixture"); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(logs.String(), "starts unconfined"); n != 1 {
		t.Errorf("unconfined WARN logged %d times:\n%s", n, logs)
	}
	if got := l.ListServers()[0].Confinement; got != "none" {
		t.Errorf("confinement = %q, want none", got)
	}
}

func TestNoSandboxPlatformRefusesIsolation(t *testing.T) {
	l, _ := loggingLoader(t, LoaderConfig{})
	cfg := fixtureServer("echo x")
	cfg.NetworkIsolation = true
	l.mu.Lock()
	err := l.startServerLocked(t.Context(), "iso", cfg)
	l.mu.Unlock()
	if !errors.Is(err, sandbox.ErrUnsupportedPlatform) || !strings.Contains(err.Error(), "network_isolation needs Linux") {
		t.Fatalf("err = %v, want a clear Linux-only refusal", err)
	}
}

// [sandbox] require cannot be met here, so it refuses rather than warns.
func TestNoSandboxPlatformRefusesRequire(t *testing.T) {
	sandbox.SetRequired([]string{sandbox.MechLandlock})
	t.Cleanup(func() { sandbox.SetRequired(nil) })
	l, _ := loggingLoader(t, LoaderConfig{})
	err := l.AddServer(t.Context(), "req", toolsSpec(fixtureServer("echo x")))
	if _, ok := errors.AsType[*sandbox.RefusedError](err); !ok {
		t.Fatalf("err = %v, want a refusal", err)
	}
}
