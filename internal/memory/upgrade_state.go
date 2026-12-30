package memory

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/jmylchreest/lobslaw/internal/dataformat"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

const contractKey = "cluster_contract"

var ErrUpgradeConflict = errors.New("upgrade transition conflict")

// errLocalOnlyBeforeContract marks a contract refusal that a lagging follower may retry later.
var errLocalOnlyBeforeContract = errors.New("local-only work requires a newer active data contract")

// localOnlyContractError carries the contract a follower must reach before retrying a refusal.
type localOnlyContractError struct {
	error
	required uint32
}

func (e localOnlyContractError) Unwrap() error { return e.error }

func readContract(tx *bolt.Tx) (dataformat.ContractState, error) {
	state := dataformat.ContractState{Active: 1}
	for _, name := range teamBuckets {
		if tx.Bucket([]byte(name)) != nil {
			state.Active = 2
			break
		}
	}
	if tx.Bucket([]byte(BucketEmbedOutbox)) != nil {
		state.Active = 3
	}
	if b := tx.Bucket([]byte(formatBucket)); b != nil {
		if raw := b.Get([]byte(contractKey)); raw != nil {
			if err := json.Unmarshal(raw, &state); err != nil {
				return state, err
			}
		} else {
			format, err := readStateFormat(tx)
			if err != nil {
				return state, err
			}
			if format.Version > 0 {
				state.Active = uint32(format.Version)
			}
		}
	}
	return state, state.Validate(dataformat.SupportedContracts())
}

func (s *Store) ContractState() (dataformat.ContractState, error) {
	var state dataformat.ContractState
	err := s.loadDB().View(func(tx *bolt.Tx) error { var err error; state, err = readContract(tx); return err })
	return state, err
}

func commandTransition(c *pb.UpgradeCommand, index uint64) dataformat.Transition {
	return dataformat.Transition{ID: c.TransitionId, Target: c.Target, Epoch: c.ExpectedEpoch, MembershipIndex: c.MembershipIndex, MembershipFingerprint: c.MembershipFingerprint, Members: c.MemberIds, Index: index}
}

func (s *Store) applyUpgrade(c *pb.UpgradeCommand, index uint64) error {
	return s.loadDB().Update(func(tx *bolt.Tx) error {
		state, err := readContract(tx)
		if err != nil {
			return err
		}
		next, err := state.Advance(c.Action, commandTransition(c, index), dataformat.SupportedContracts())
		if err != nil {
			return fmt.Errorf("%w: %v", ErrUpgradeConflict, err)
		}
		if next.Active != state.Active {
			if err := activateContract(tx, next.Active, s.cipher); err != nil {
				return err
			}
		}
		raw, err := json.Marshal(next)
		if err != nil {
			return err
		}
		b, err := tx.CreateBucketIfNotExists([]byte(formatBucket))
		if err != nil {
			return err
		}
		if err := b.Put([]byte(contractKey), raw); err != nil {
			return err
		}
		if next.Active != state.Active {
			if next.Active >= 3 {
				if err := s.backfillEmbedOutbox(tx); err != nil {
					return err
				}
			}
			if err := s.rebuildDerived(tx); err != nil {
				return err
			}
		}
		// Publish the activation and its replay watermark in the same transaction.
		var buf [8]byte
		binary.BigEndian.PutUint64(buf[:], index)
		sealed, err := s.cipher.Seal(buf[:])
		if err != nil {
			return err
		}
		meta, err := tx.CreateBucketIfNotExists([]byte(BucketRaftMeta))
		if err != nil {
			return err
		}
		return meta.Put([]byte(KeyLastAppliedIndex), sealed)
	})
}

// Feature branches extend this transaction with their actual schema migration.
// Contract 4 adds no bucket: it only admits AgentCommitment.watch.
func activateContract(tx *bolt.Tx, target uint32, cipher *crypto.Cipher) error {
	if target == 1 {
		return nil
	}
	protocol := dataformat.StateProtocol(int(target))
	if protocol == "" {
		return fmt.Errorf("unsupported contract %d", target)
	}
	for _, name := range teamBuckets {
		if _, err := tx.CreateBucketIfNotExists([]byte(name)); err != nil {
			return err
		}
	}
	if target >= contractEmbedOutbox {
		if _, err := tx.CreateBucketIfNotExists([]byte(BucketEmbedOutbox)); err != nil {
			return err
		}
	}
	if target >= contractReviewState {
		for _, name := range reviewBuckets {
			if _, err := tx.CreateBucketIfNotExists([]byte(name)); err != nil {
				return err
			}
		}
	}
	if target >= contractReviewRetirement {
		if err := activateReviewRetirement(tx, cipher); err != nil {
			return err
		}
	}
	if target >= contractReviewAdmissions {
		if _, err := tx.CreateBucketIfNotExists([]byte(bucketReviewInboxAdmissions)); err != nil {
			return err
		}
	}
	if target >= contractReviewHistory {
		if err := activateReviewHistory(tx, cipher, target); err != nil {
			return err
		}
	}
	return writeStateFormat(tx, StateFormat{Version: int(target), Protocol: protocol})
}

func sessionAppendNeedsExpectation(entry *pb.LogEntry, state dataformat.ContractState) bool {
	record := entry.GetSessionAppend()
	return state.Active >= contractSessionCAS && record != nil && record.ExpectedSession == nil
}

// validateContractEntry runs before proposal as well as on every replica. Feature
// branches add explicit new-payload gates here, including nested archive batches.
func validateContractEntry(entry *pb.LogEntry, state dataformat.ContractState) error {
	if err := validateLogEntrySupport(entry); err != nil {
		return err
	}
	if _, ok := entry.Payload.(*pb.LogEntry_EmbedOutboxUpdate); ok && state.Active < contractEmbedOutbox {
		return errors.New("embedding outbox requires active data contract 3")
	}
	if state.Active < contractReviewAdmissions && isReviewInbox(entry.GetBotInbox()) {
		return errors.New("review inbox requires active data contract 13")
	}
	if state.Active < contractReviewHistory && usesReviewHistory(entry) {
		return errors.New("review history requires active data contract 14")
	}
	if state.Active < contractTaskRestart && usesTaskRestart(entry) {
		return errors.New("task restart requires active data contract 15")
	}
	if state.Active < contractSessionCAS && entry.GetSessionAppend().GetExpectedSession() != nil {
		return errors.New("conditional session writes require active data contract 16")
	}
	// Contracts 12 and later skip the generic field walk below, so local-only is gated here, payloads included.
	if err := localOnlyRefused(entry, state.Active); err != nil {
		return err
	}
	if state.Active >= contractReviewRetirement {
		return nil
	}
	if c := fieldAbove(entry.ProtoReflect(), state.Active); c != 0 {
		return fmt.Errorf("%s requires active data contract %d", contractFeatures[c], c)
	}
	switch p := entry.Payload.(type) {
	case *pb.LogEntry_Bot, *pb.LogEntry_Group, *pb.LogEntry_BotInbox, *pb.LogEntry_TaskAdmission:
		if state.Active < contractTeams {
			return fmt.Errorf("team records require active data contract 2")
		}
	case *pb.LogEntry_ArchiveBatch:
		for _, record := range p.ArchiveBatch.Records {
			if state.Active < contractTeams && (record.Kind == "bots" || record.Kind == "groups" || record.Kind == "inbox") {
				return fmt.Errorf("team archive import requires active data contract 2")
			}
			if c := archiveRecordAbove(record, state.Active); c != 0 {
				return fmt.Errorf("%s import requires active data contract %d", contractFeatures[c], c)
			}
		}
	}
	return nil
}

// localOnlyField identifies the gated field by descriptor rather than by name strings.
var localOnlyField = (&pb.WorkRestrictions{}).ProtoReflect().Descriptor().Fields().ByName("local_only")

// sessionLocalOnlyField is the sticky local-only marker on a session.
var sessionLocalOnlyField = (&pb.SessionRecord{}).ProtoReflect().Descriptor().Fields().ByName("local_only")

// sessionFloorField prevents forwarding producers from stripping the stored execution floor.
var sessionFloorField = (&pb.SessionRecord{}).ProtoReflect().Descriptor().Fields().ByName("routing_floor")

// continuationFloorField identifies execution metadata that older replicas must not drop.
var continuationFloorField = (&pb.Continuation{}).ProtoReflect().Descriptor().Fields().ByName("routing_min_trust_tier")

// localOnlyRefused gates work restrictions at 17 and persisted execution floors at 19.
func localOnlyRefused(entry *pb.LogEntry, active uint32) error {
	// Check the highest requirement first so a prepared lower contract cannot make a mixed write retryable.
	for _, required := range []uint32{contractSessionFloor, contractLocalOnly} {
		if active >= required {
			continue
		}
		if containsLocalOnly(entry.ProtoReflect(), required-1) {
			return localOnlyContractError{fmt.Errorf("%w: work carries local-only restriction", errLocalOnlyBeforeContract), required}
		}
		if hasLocalOnlyPayload(entry, required-1) {
			return localOnlyContractError{fmt.Errorf("%w: batch carries local-only payload", errLocalOnlyBeforeContract), required}
		}
	}
	return nil
}

// containsLocalOnly walks the entire tree for local_only; fieldAbove stops at the first gated field.
func containsLocalOnly(message protoreflect.Message, active uint32) bool {
	found := false
	message.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		if found {
			return false
		}
		if (field == localOnlyField || field == sessionLocalOnlyField || field == sessionFloorField || field == continuationFloorField) && fieldContract(field) > active {
			found = true
			return false
		}
		switch {
		case field.IsMap():
			if field.MapValue().Kind() == protoreflect.MessageKind {
				value.Map().Range(func(_ protoreflect.MapKey, v protoreflect.Value) bool {
					found = containsLocalOnly(v.Message(), active)
					return !found
				})
			}
		case field.IsList():
			if field.Kind() == protoreflect.MessageKind {
				list := value.List()
				for i := 0; i < list.Len() && !found; i++ {
					found = containsLocalOnly(list.Get(i).Message(), active)
				}
			}
		case field.Kind() == protoreflect.MessageKind:
			found = containsLocalOnly(value.Message(), active)
		}
		return !found
	})
	return found
}

// hasLocalOnlyPayload decodes opaque archive and share batch payloads looking for local_only work.
func hasLocalOnlyPayload(entry *pb.LogEntry, active uint32) bool {
	switch p := entry.Payload.(type) {
	case *pb.LogEntry_ArchiveBatch:
		return slices.ContainsFunc(p.ArchiveBatch.Records, func(r *pb.ArchiveMutation) bool { return containsLocalOnlyRecord(r, active) })
	case *pb.LogEntry_ShareBatch:
		return slices.ContainsFunc(p.ShareBatch.Mutations, func(m *pb.ShareMutation) bool { return containsLocalOnlyMutation(m, active) })
	}
	return false
}

// decodeArchivePayload resolves an opaque mutation payload; bool false marks an unknown kind or corrupt payload.
func decodeArchivePayload(kind string, payload []byte) (protoreflect.Message, bool) {
	resolved, err := findArchiveKind(kind)
	if err != nil {
		return nil, false
	}
	msg := proto.Clone(resolved.message)
	if proto.Unmarshal(payload, msg) != nil {
		return nil, false
	}
	return msg.ProtoReflect(), true
}

func containsLocalOnlyRecord(record *pb.ArchiveMutation, active uint32) bool {
	if record.Delete {
		return false
	}
	msg, ok := decodeArchivePayload(record.Kind, record.Payload)
	return ok && containsLocalOnly(msg, active)
}

func containsLocalOnlyMutation(mutation *pb.ShareMutation, active uint32) bool {
	msg, ok := decodeArchivePayload(mutation.Kind, mutation.Payload)
	return ok && containsLocalOnly(msg, active)
}

// archiveRecordAbove walks an imported payload: a gated one halts a replica at apply, as contract 2's do; an unreadable one stays the import's own error.
func archiveRecordAbove(record *pb.ArchiveMutation, active uint32) uint32 {
	if record.Delete {
		return 0
	}
	msg, ok := decodeArchivePayload(record.Kind, record.Payload)
	if !ok {
		return 0
	}
	return fieldAbove(msg, active)
}

// WatchStateActive reads the replicated contract before anything writes watch state.
func (s *Store) WatchStateActive() bool {
	state, err := s.ContractState()
	return err == nil && state.Active >= contractWatchState
}

// EmbeddingOutboxActive reads the replicated contract for immediate indexing.
func (n *RaftNode) EmbeddingOutboxActive() bool {
	state, err := n.fsm.store.ContractState()
	return err == nil && state.Active >= 3
}
