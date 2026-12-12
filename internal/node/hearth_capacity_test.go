package node

import (
	"errors"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
)

func TestHearthStoreReservesCompletionSpace(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	store := hearthStore{key: key}
	for _, r := range []hearth.WorkspaceRecord{
		{Data: make([]byte, hearthJSONLimit-1), ReserveBytes: 512},
		{Data: []byte("{}"), ReserveBytes: hearthCompressedLimit},
	} {
		if err := store.Save(t.Context(), "user:alice", r); !errors.Is(err, hearth.ErrWorkspaceFull) {
			t.Fatalf("quota error: %v", err)
		}
	}
}
