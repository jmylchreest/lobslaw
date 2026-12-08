package node

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/signalcli"
	"github.com/jmylchreest/lobslaw/internal/singleton"

	"github.com/jmylchreest/lobslaw/pkg/config"
)

func TestSignalPathsDefaultUnderDataDirAndListToolGrants(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{}
	cfg.Cluster.DataDir = "/var/lib/lobslaw"
	cfg.Gateway.IncomingDir = "/srv/incoming"
	cfg.Storage.Mounts = []config.StorageMountConfig{{Label: "ws", Type: "local", Path: "/srv/workspace"}}
	dir, forbidden, err := SignalPaths(cfg, config.GatewayChannelConfig{Type: "signal"})
	if err != nil {
		t.Fatal(err)
	}
	if dir != filepath.Join("/var/lib/lobslaw", signalDataDirName) {
		t.Fatalf("data dir %q", dir)
	}
	for _, want := range []string{"/srv/incoming", "/srv/workspace", "/tmp", "/dev/shm", filepath.Join("/var/lib/lobslaw", mcpCacheDirName)} {
		if !slices.Contains(forbidden, want) {
			t.Errorf("forbidden %q lacks %q", forbidden, want)
		}
	}

	dir, _, err = SignalPaths(cfg, config.GatewayChannelConfig{Type: "signal", SignalDataDir: "/keys/signal"})
	if err != nil || dir != "/keys/signal" {
		t.Fatalf("configured dir = %q, %v", dir, err)
	}
	if _, _, err := SignalPaths(&config.Config{}, config.GatewayChannelConfig{Type: "signal"}); err == nil {
		t.Fatal("no data_dir and no signal_data_dir accepted")
	}
}

// Two signal-cli processes for one account must never overlap: the old
// holder's child is gone before the lease could expire for another node.
func TestSignalChildStopsInsideItsLease(t *testing.T) {
	t.Parallel()
	if stop := singleton.LeaseStaleAfter(signalLeaseTTL) + signalcli.StopGrace + signalClockSkew; stop >= signalLeaseTTL {
		t.Fatalf("signal-cli may run %s after the last renewal, not inside the %s lease", stop, signalLeaseTTL)
	}
}
