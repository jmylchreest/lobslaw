package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

const (
	clusterSettingsSeed  = "lobslaw-cluster-settings"
	clusterSettingsOwner = "cluster"
	clusterSettingsKind  = "settings"

	// ClusterSettingsMaxBytes bounds the plaintext payload of the cluster settings record.
	ClusterSettingsMaxBytes = 128 << 10
)

var (
	// ErrClusterSettingsNoKey is returned when a save or load has no memory key to seal with.
	ErrClusterSettingsNoKey = errors.New("cluster settings: memory key required")
	// ErrClusterSettingsTooLarge is returned when the payload exceeds ClusterSettingsMaxBytes.
	ErrClusterSettingsTooLarge = errors.New("cluster settings: payload too large")
)

// ClusterSetting is one stored override, with who set it and when.
type ClusterSetting struct {
	Value     json.RawMessage `json:"value"`
	UpdatedBy string          `json:"updated_by"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// ClusterSettings is the decoded cluster record; Revision is the compare-and-swap token.
type ClusterSettings struct {
	Revision uint64
	Values   map[string]ClusterSetting
}

// ClusterSettingsID is the fixed id of the single cluster settings record.
func ClusterSettingsID() string {
	sum := sha256.Sum256([]byte(clusterSettingsSeed))
	return hex.EncodeToString(sum[:])
}

// ClusterSettingsStore keeps the cluster-wide setting overrides as one sealed, CAS-protected record.
type ClusterSettingsStore struct {
	raft  *RaftNode
	store *Store
	key   crypto.Key
}

// NewClusterSettingsStore returns a store; raft may be nil for read-only use.
func NewClusterSettingsStore(raft *RaftNode, store *Store, key crypto.Key) *ClusterSettingsStore {
	return &ClusterSettingsStore{raft: raft, store: store, key: key}
}

// Load reads the local replica of the record; a missing record is revision zero with no values.
func (s *ClusterSettingsStore) Load() (ClusterSettings, error) {
	raw, err := s.store.Get(BucketIntegrationSettings, ClusterSettingsID())
	if IsCredentialNotFound(err) {
		return ClusterSettings{Values: map[string]ClusterSetting{}}, nil
	}
	if err != nil {
		return ClusterSettings{}, err
	}
	var r pb.IntegrationStateRecord
	if err := proto.Unmarshal(raw, &r); err != nil {
		return ClusterSettings{}, err
	}
	if r.Owner != clusterSettingsOwner || r.Kind != clusterSettingsKind {
		return ClusterSettings{}, errors.New("cluster settings: ownership mismatch")
	}
	if s.key == (crypto.Key{}) {
		return ClusterSettings{}, ErrClusterSettingsNoKey
	}
	plain, err := crypto.Open(s.key, r.Data)
	if err != nil {
		return ClusterSettings{}, fmt.Errorf("cluster settings: open: %w", err)
	}
	out := ClusterSettings{Revision: r.Revision, Values: map[string]ClusterSetting{}}
	if err := json.Unmarshal(plain, &out.Values); err != nil {
		return ClusterSettings{}, fmt.Errorf("cluster settings: decode: %w", err)
	}
	return out, nil
}

// Save writes next.Values if the stored revision still equals next.Revision, else it returns ErrClaimConflict.
func (s *ClusterSettingsStore) Save(ctx context.Context, next ClusterSettings) error {
	if s.key == (crypto.Key{}) {
		return ErrClusterSettingsNoKey
	}
	if s.raft == nil {
		return errors.New("cluster settings: no raft node")
	}
	plain, err := json.Marshal(next.Values)
	if err != nil {
		return err
	}
	if len(plain) > ClusterSettingsMaxBytes {
		return ErrClusterSettingsTooLarge
	}
	sealed, err := crypto.Seal(s.key, plain)
	if err != nil {
		return err
	}
	id := ClusterSettingsID()
	rec := &pb.IntegrationStateRecord{Id: id, Owner: clusterSettingsOwner, Kind: clusterSettingsKind, Data: sealed, Revision: next.Revision}
	raw, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_CLAIM, Id: id, ExpectedRevision: &next.Revision, Payload: &pb.LogEntry_IntegrationSettings{IntegrationSettings: rec}})
	if err != nil {
		return err
	}
	result, err := s.raft.ApplyOrForward(ctx, raw, credentialApplyTimeout)
	if err != nil {
		return err
	}
	if failure, ok := result.(error); ok {
		return failure
	}
	return nil
}
