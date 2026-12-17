package memory

import (
	"bytes"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
)

func testClusterSetting(value string) ClusterSetting {
	return ClusterSetting{Value: json.RawMessage(value), UpdatedBy: "user:alice", UpdatedAt: time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)}
}

func TestClusterSettingsAreSealedDurableAndConditional(t *testing.T) {
	stack := newTestServiceStack(t)
	s := NewClusterSettingsStore(stack.raft, stack.store, stack.store.key)
	ctx := t.Context()

	first, err := s.Load()
	if err != nil || first.Revision != 0 || len(first.Values) != 0 {
		t.Fatalf("initial load = %+v, %v", first, err)
	}
	first.Values["compute.max_recall"] = testClusterSetting(`7`)
	if err := s.Save(ctx, first); err != nil {
		t.Fatal(err)
	}

	raw, err := stack.store.Get(BucketIntegrationSettings, ClusterSettingsID())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("compute.max_recall")) || bytes.Contains(raw, []byte("alice")) {
		t.Fatal("cluster settings were stored in clear text")
	}

	got, err := s.Load()
	if err != nil || got.Revision != 1 || string(got.Values["compute.max_recall"].Value) != "7" || got.Values["compute.max_recall"].UpdatedBy != "user:alice" {
		t.Fatalf("persisted = %+v, %v", got, err)
	}

	if err := s.Save(ctx, first); !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("stale revision save = %v, want ErrClaimConflict", err)
	}

	got.Values["compute.max_recall"] = testClusterSetting(`9`)
	if err := s.Save(ctx, got); err != nil {
		t.Fatal(err)
	}
	if again, _ := s.Load(); again.Revision != 2 || string(again.Values["compute.max_recall"].Value) != "9" {
		t.Fatalf("after second save = %+v", again)
	}
}

func TestClusterSettingsRefuseWithoutKeyOrOverSize(t *testing.T) {
	stack := newTestServiceStack(t)
	ctx := t.Context()

	keyless := NewClusterSettingsStore(stack.raft, stack.store, crypto.Key{})
	if err := keyless.Save(ctx, ClusterSettings{Values: map[string]ClusterSetting{"k": testClusterSetting(`1`)}}); !errors.Is(err, ErrClusterSettingsNoKey) {
		t.Fatalf("keyless save = %v, want ErrClusterSettingsNoKey", err)
	}
	if _, err := stack.store.Get(BucketIntegrationSettings, ClusterSettingsID()); err == nil {
		t.Fatal("a keyless save wrote a record")
	}

	s := NewClusterSettingsStore(stack.raft, stack.store, stack.store.key)
	big := ClusterSettings{Values: map[string]ClusterSetting{"k": {Value: json.RawMessage(`"` + string(bytes.Repeat([]byte("x"), ClusterSettingsMaxBytes)) + `"`)}}}
	if err := s.Save(ctx, big); !errors.Is(err, ErrClusterSettingsTooLarge) {
		t.Fatalf("oversize save = %v, want ErrClusterSettingsTooLarge", err)
	}

	ok := ClusterSettings{Values: map[string]ClusterSetting{"k": testClusterSetting(`1`)}}
	if err := s.Save(ctx, ok); err != nil {
		t.Fatal(err)
	}
	if _, err := keyless.Load(); !errors.Is(err, ErrClusterSettingsNoKey) {
		t.Fatalf("keyless load of an existing record = %v, want ErrClusterSettingsNoKey", err)
	}
	other, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewClusterSettingsStore(stack.raft, stack.store, other).Load(); err == nil {
		t.Fatal("a record opened under the wrong key")
	}
}

func TestClusterSettingsChangeHookFiresForTheClusterRecordOnly(t *testing.T) {
	stack := newTestServiceStack(t)
	var mu sync.Mutex
	var ids []string
	stack.raft.fsm.SetIntegrationSettingsChangeCallback(func(id string) {
		mu.Lock()
		defer mu.Unlock()
		ids = append(ids, id)
	})
	connector := NewConnectorSettingsStore(stack.raft, stack.store, stack.store.key, "google-calendar")
	alice := turn.WithIdentity(t.Context(), turn.Identity{Principal: "user:alice"})
	rec, err := connector.Get(alice)
	if err != nil {
		t.Fatal(err)
	}
	rec.Data = []byte(`{}`)
	if err := connector.Save(alice, rec); err != nil {
		t.Fatal(err)
	}
	cluster := NewClusterSettingsStore(stack.raft, stack.store, stack.store.key)
	if err := cluster.Save(t.Context(), ClusterSettings{Values: map[string]ClusterSetting{"k": testClusterSetting(`1`)}}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(ids) != 2 || ids[0] == ClusterSettingsID() || ids[1] != ClusterSettingsID() {
		t.Fatalf("hook ids = %v; want the connector id then the cluster id", ids)
	}
}

// The write is an ordinary CLAIM on a bucket and payload every released build knows, so it needs no contract.
func TestClusterSettingsApplyIdenticallyBeforeAndAfterContract14(t *testing.T) {
	load := func(t *testing.T, activate bool) ClusterSettings {
		t.Helper()
		stack := newTestServiceStack(t)
		if activate {
			activateDirect(t, stack.store, contractReviewHistory)
		}
		s := NewClusterSettingsStore(stack.raft, stack.store, stack.store.key)
		next := ClusterSettings{Values: map[string]ClusterSetting{"compute.max_recall": testClusterSetting(`7`)}}
		if err := s.Save(t.Context(), next); err != nil {
			t.Fatalf("save (contract 14 active=%v): %v", activate, err)
		}
		next, err := s.Load()
		if err != nil {
			t.Fatal(err)
		}
		next.Values["compute.max_recall"] = testClusterSetting(`8`)
		if err := s.Save(t.Context(), next); err != nil {
			t.Fatalf("second save (contract 14 active=%v): %v", activate, err)
		}
		got, err := s.Load()
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	before, after := load(t, false), load(t, true)
	if before.Revision != 2 || after.Revision != before.Revision || string(after.Values["compute.max_recall"].Value) != string(before.Values["compute.max_recall"].Value) {
		t.Fatalf("contract 14 changed the outcome: before=%+v after=%+v", before, after)
	}
}
