package config

import (
	"errors"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestSnapshotConfigDefaults(t *testing.T) {
	t.Parallel()
	got := SnapshotConfig{}.WithDefaults()
	if got.Interval != time.Hour || got.KeepLast != 24 || got.KeepWithin != 0 {
		t.Fatalf("defaults = %+v, want 1h, keep_last 24, keep_within 0", got)
	}
	both := SnapshotConfig{KeepWithin: 72 * time.Hour}.WithDefaults()
	if both.KeepLast != 24 || both.KeepWithin != 72*time.Hour {
		t.Errorf("keep_last must stay a floor beside keep_within, got %+v", both)
	}
}

func TestSnapshotConfigValidate(t *testing.T) {
	t.Parallel()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	good := id.Recipient().String()
	tests := []struct {
		name string
		cfg  SnapshotConfig
		ok   bool
	}{
		{"empty", SnapshotConfig{}, true},
		{"valid", SnapshotConfig{Recipients: []string{good}, Interval: 5 * time.Minute, KeepLast: 3}, true},
		{"bad recipient", SnapshotConfig{Recipients: []string{"not-a-key"}}, false},
		{"one bad of two", SnapshotConfig{Recipients: []string{good, "age1nope"}}, false},
		{"interval too short", SnapshotConfig{Interval: time.Minute}, false},
		{"negative keep_last", SnapshotConfig{KeepLast: -1}, false},
		{"negative keep_within", SnapshotConfig{KeepWithin: -time.Hour}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := tc.cfg.Validate()
			if tc.ok && err != nil {
				t.Fatalf("Validate() = %v", err)
			}
			if !tc.ok && !errors.Is(err, types.ErrInvalidConfig) {
				t.Fatalf("Validate() = %v, want ErrInvalidConfig", err)
			}
		})
	}
}

func TestLoadReadsSnapshotExportKeys(t *testing.T) {
	t.Parallel()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	path := writeTempConfig(t, "[memory.snapshot]\ntarget = \"storage:x\"\nrecipients = [\""+id.Recipient().String()+"\"]\ninterval = \"30m\"\nkeep_last = 7\nkeep_within = \"72h\"\n")
	cfg, err := Load(LoadOptions{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	s := cfg.Memory.Snapshot
	if len(s.Recipients) != 1 || s.Interval != 30*time.Minute || s.KeepLast != 7 || s.KeepWithin != 72*time.Hour {
		t.Fatalf("snapshot = %+v", s)
	}
	bad := writeTempConfig(t, "[memory.snapshot]\nrecipients = [\"nope\"]\n")
	if _, err := Load(LoadOptions{Path: bad}); !errors.Is(err, types.ErrInvalidConfig) {
		t.Fatalf("bad recipient load = %v, want ErrInvalidConfig", err)
	}
	short := writeTempConfig(t, "[memory.snapshot]\ninterval = \"1m\"\n")
	if _, err := Load(LoadOptions{Path: short}); !errors.Is(err, types.ErrInvalidConfig) {
		t.Fatalf("short interval load = %v, want ErrInvalidConfig", err)
	}
}
