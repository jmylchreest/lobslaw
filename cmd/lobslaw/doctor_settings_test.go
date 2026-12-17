package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/raft"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/settings"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
)

func storeClusterOverrides(t *testing.T, dir string, key crypto.Key, values map[string]int) {
	t.Helper()
	store, err := memory.OpenStore(filepath.Join(dir, "state.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	_, transport := raft.NewInmemTransport("doctor-node")
	r, err := memory.NewRaft(memory.RaftConfig{NodeID: "doctor-node", LocalAddr: "doctor-node", DataDir: dir, Bootstrap: true, Transport: transport}, memory.NewFSM(store))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for !r.IsLeader() || r.Barrier(time.Second) != nil {
		if time.Now().After(deadline) {
			t.Fatal("raft leader not ready")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cluster := memory.NewClusterSettingsStore(r, store, key)
	next, err := cluster.Load()
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range values {
		raw, _ := json.Marshal(v)
		next.Values[k] = memory.ClusterSetting{Value: raw, UpdatedBy: "user:alice", UpdatedAt: time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)}
	}
	if err := cluster.Save(context.Background(), next); err != nil {
		t.Fatal(err)
	}
	if err := r.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestDoctorListsStoredOverridesThatDifferFromTheFile(t *testing.T) {
	dir := t.TempDir()
	var key crypto.Key
	if _, err := rand.Read(key[:]); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOBSLAW_ENV", filepath.Join(dir, "no-such.env"))
	t.Setenv("LOBSLAW_MEMORY_KEY", "")
	t.Setenv("TEST_MEMORY_KEY", base64.StdEncoding.EncodeToString(key[:]))
	storeClusterOverrides(t, dir, key, map[string]int{settings.KeyMaxToolCalls: 7, settings.KeyMaxRecall: 3})

	cfg := &config.Config{Compute: config.ComputeConfig{Limits: config.LimitsConfig{MaxToolCallsPerTurn: 20}}}
	cfg.Cluster.DataDir = dir
	cfg.Memory.Encryption.KeyRef = "env:TEST_MEMORY_KEY"
	detail, err := doctorEnv{cfg: cfg, cfgPath: filepath.Join(dir, "config.toml")}.checkSettingsOverrides()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, "1 stored override(s) differ from config.toml") ||
		!strings.Contains(detail, "compute.limits.max_tool_calls_per_turn: file 20, stored 7 by user:alice at 2026-12-17T09:00:00Z") {
		t.Fatalf("doctor detail = %q", detail)
	}
	if strings.Contains(detail, "max_recall: file") {
		t.Fatalf("an override equal to the file value was listed: %q", detail)
	}
}

func TestDoctorSaysWhenNoOverrideDiffersOrTheStateIsUnreadable(t *testing.T) {
	file := &config.ComputeConfig{Limits: config.LimitsConfig{MaxToolCallsPerTurn: 20}}
	raw, _ := json.Marshal(20)
	same := memory.ClusterSettings{Values: map[string]memory.ClusterSetting{settings.KeyMaxToolCalls: {Value: raw}}}
	if got := describeOverrides(file, same); got != "no stored override differs from config.toml" {
		t.Fatalf("describeOverrides = %q", got)
	}
	bogus := memory.ClusterSettings{Values: map[string]memory.ClusterSetting{"cluster.data_dir": {Value: raw}}}
	if got := describeOverrides(file, bogus); !strings.Contains(got, "ignored (not valid live settings): cluster.data_dir") {
		t.Fatalf("describeOverrides = %q", got)
	}

	cfg := &config.Config{}
	cfg.Cluster.DataDir = t.TempDir()
	detail, err := doctorEnv{cfg: cfg, cfgPath: "/tmp/config.toml"}.checkSettingsOverrides()
	if err != nil || !strings.HasPrefix(detail, "not checked: ") {
		t.Fatalf("missing state.db gave %q, %v; want a not-checked note and no failure", detail, err)
	}
}
