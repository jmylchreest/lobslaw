package node

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

const hearthRecordKind = "hob-hearth-v1"
const hearthJSONLimit = 32 << 20
const hearthCompressedLimit = 1 << 20

// Use the existing durable, private integration envelope and Raft CAS, in a
// distinct namespace. It travels in ordinary snapshots and is not agent memory.
type hearthStore struct {
	store *memory.Store
	raft  *memory.RaftNode
	key   crypto.Key
}

func hearthRecordID(owner string) string {
	sum := sha256.Sum256([]byte(hearthRecordKind + "\x00" + owner))
	return hex.EncodeToString(sum[:])
}

func (s hearthStore) Load(ctx context.Context) (map[string]hearth.WorkspaceRecord, error) {
	records := make(map[string]hearth.WorkspaceRecord)
	err := s.store.ForEach(memory.BucketIntegrationSettings, func(id string, b []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var rec pb.IntegrationStateRecord
		if err := proto.Unmarshal(b, &rec); err != nil {
			return err
		}
		if rec.Kind != hearthRecordKind {
			return nil
		}
		if id != rec.Id || id != hearthRecordID(rec.Owner) || !strings.HasPrefix(rec.Owner, "user:") {
			return errors.New("hearth: invalid workspace identity")
		}
		data, err := decodeHearthRecord(s.key, rec.Data)
		if err != nil {
			return err
		}
		records[rec.Owner] = hearth.WorkspaceRecord{Revision: rec.Revision, Data: data}
		return nil
	})
	return records, err
}

func decodeHearthRecord(key crypto.Key, sealed []byte) ([]byte, error) {
	if len(sealed) > hearthCompressedLimit+128 {
		return nil, errors.New("hearth: oversized workspace record")
	}
	data, err := crypto.Open(key, sealed)
	if err != nil {
		return nil, err
	}
	r, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	plain, err := io.ReadAll(io.LimitReader(r, hearthJSONLimit+1))
	if len(plain) > hearthJSONLimit {
		return nil, errors.New("hearth: oversized workspace record")
	}
	return plain, err
}

func (s hearthStore) Save(ctx context.Context, owner string, record hearth.WorkspaceRecord) error {
	if !strings.HasPrefix(owner, "user:") || s.key == (crypto.Key{}) {
		return errors.New("hearth: invalid owner or missing workspace key")
	}
	if record.ReserveBytes < 0 || len(record.Data) > hearthJSONLimit-record.ReserveBytes {
		return hearth.ErrWorkspaceFull
	}
	var packed bytes.Buffer
	w := gzip.NewWriter(&packed)
	if _, err := w.Write(record.Data); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	if packed.Len() > hearthCompressedLimit-record.ReserveBytes {
		return hearth.ErrWorkspaceFull
	}
	sealed, err := crypto.Seal(s.key, packed.Bytes())
	if err != nil {
		return err
	}
	id := hearthRecordID(owner)
	rec := &pb.IntegrationStateRecord{Id: id, Owner: owner, Kind: hearthRecordKind, Data: sealed}
	raw, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_CLAIM, Id: id, ExpectedRevision: &record.Revision, Payload: &pb.LogEntry_IntegrationSettings{IntegrationSettings: rec}})
	if err != nil {
		return err
	}
	result, err := s.raft.ApplyOrForward(ctx, raw, 5*time.Second)
	if err != nil {
		return err
	}
	if failure, ok := result.(error); ok {
		return failure
	}
	return nil
}
