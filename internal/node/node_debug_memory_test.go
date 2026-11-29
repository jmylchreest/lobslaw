package node

import (
	"log/slog"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestDebugMemoryReportsEmbeddingOutbox(t *testing.T) {
	t.Parallel()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.OpenStore(filepath.Join(t.TempDir(), "state.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	memorytest.ActivateEmbeddingOutbox(t, store)
	for _, entry := range []*lobslawv1.EmbedOutboxRecord{{RecordId: "pending"}, {RecordId: "failed", Attempts: 5, Failed: true}} {
		raw, err := proto.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Put(memory.BucketEmbedOutbox, entry.RecordId, raw); err != nil {
			t.Fatal(err)
		}
	}
	inspector := &debugInspector{n: &Node{store: store, log: slog.Default()}}
	stats := inspector.DebugMemoryStats()
	if stats["embed_outbox_depth"] != 2 || stats["embed_outbox_failed"] != 1 {
		t.Fatalf("outbox counts absent or wrong: %v", stats)
	}
	if err := store.Delete(memory.BucketEmbedOutbox, "pending"); err != nil {
		t.Fatal(err)
	}
	stats = inspector.DebugMemoryStats()
	if stats["embed_outbox_depth"] != 1 || stats["embed_outbox_failed"] != 1 {
		t.Fatalf("outbox counts stale: %v", stats)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	stats = inspector.DebugMemoryStats()
	if stats["embed_outbox_depth"] != -1 || stats["embed_outbox_failed"] != -1 {
		t.Fatalf("unreadable outbox reported healthy counts: %v", stats)
	}

}
