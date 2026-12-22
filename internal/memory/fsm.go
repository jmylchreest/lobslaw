package memory

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/jmylchreest/lobslaw/internal/turn"

	"github.com/hashicorp/raft"
	bolt "go.etcd.io/bbolt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// ErrClaimConflict is returned from FSM.Apply when a LOG_OP_CLAIM
// entry's expected_claimer didn't match the record's current claim.
// Callers (the scheduler) treat this as "another node already won
// the claim — skip."
var ErrClaimConflict error = claimConflictError{}

type claimConflictError struct{}

func (claimConflictError) Is(target error) bool { return target == types.ErrConflict }

func (claimConflictError) Error() string { return "fsm: claim conflict" }
func (claimConflictError) GRPCStatus() *status.Status {
	return status.New(codes.Aborted, "fsm: claim conflict")
}

// FSM is the raft.FSM implementation backed by Store. Apply
// unmarshals each log entry as a LogEntry proto and dispatches
// to the appropriate bucket by payload type.
type FSM struct {
	mu      sync.RWMutex
	store   *Store
	failed  chan struct{}
	failure atomic.Pointer[fsmFailure]

	// lastApplied* caches the highest raft index applied, so the
	// already-applied check in Apply is not a bbolt read per entry.
	// Guarded separately from mu: Apply holds mu for the whole entry
	// and setLastApplied runs inside that, so sharing one lock would
	// need it to be reentrant.
	lastAppliedMu     sync.Mutex
	lastAppliedIdx    uint64
	lastAppliedCached bool

	// applyIndex is the raft index being applied (0 outside Apply); applyWrote records that its write transaction also stored that index.
	applyIndex uint64
	applyWrote bool

	// CALLBACK CONTRACT (applies to every *Change field below):
	//
	// Callbacks fire SYNCHRONOUSLY under f.mu after a successful Apply.
	// They MUST NOT block AND they MUST NOT acquire any lock that the
	// caller of raft.Apply might hold — doing so deadlocks because the
	// mutator is currently waiting for raft.Apply to return.
	//
	// Concrete deadlock pattern (caught by the soul-tune callback):
	//
	//   goroutine A (mutator):
	//     a.mu.Lock()              // user-side lock
	//     raft.Apply(...)          // blocks until FSM applies + replicates
	//
	//   goroutine B (FSM Apply, fired by raft):
	//     f.mu.Lock()
	//     f.<bucket>Change()       // synchronous callback
	//       a.mu.Lock()            // ← deadlock: A holds it, never releases
	//                              //   because A is waiting on raft.Apply
	//                              //   which is blocked on this Apply.
	//
	// Callback authors should either (a) take no user-side locks at all,
	// (b) defer the work onto a goroutine, or (c) use a trylock pattern
	// and skip the update when contended (the next callback fire will
	// catch up). The soul-tune callback uses (b); the storage callback
	// is safe under (a) because Reconcile takes the storage manager's
	// lock which no caller of AddMount/RemoveMount holds during apply.

	// schedulerChange is fired (if non-nil) after every successful
	// apply that touched scheduled_tasks or commitments. Lets the
	// scheduler wake on remote-originated writes without polling.
	// Nil-safe; Scheduler wires this at construction.
	schedulerChange func()

	// storageChange is fired after every successful apply that
	// touched storage_mounts. Lets the storage Service reconcile
	// the local Manager with the replicated config.
	storageChange func()

	// soulTuneChange is fired after every successful apply that
	// touched soul_tune. Lets the Adjuster refresh its in-memory
	// view so a remote leader's mutation propagates without a
	// process restart.
	soulTuneChange func()

	// integrationSettingsChange fires after each apply touching integration_settings (and a restore, with no id).
	integrationSettingsChange func(id string)

	// selfTaughtChange fires after every successful apply that touches
	// a self-taught bucket, so a skill written on ANOTHER node
	// materialises here when its entry replicates rather than whenever
	// a poll next happens to run.
	selfTaughtChange func()
}

// NewFSM wraps a Store as a Raft FSM.
func NewFSM(store *Store) *FSM {
	return &FSM{store: store, failed: make(chan struct{})}
}

// SetSchedulerChangeCallback registers a callback that fires after
// each FSM.Apply that touches BucketScheduledTasks or
// BucketCommitments. Passing nil clears the callback. Safe to call
// from any goroutine; the callback itself is invoked under the
// FSM's write lock so it must not block.
func (f *FSM) SetSchedulerChangeCallback(cb func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.schedulerChange = cb
}

// SetStorageChangeCallback registers a callback that fires after
// each FSM.Apply that touches BucketStorageMounts. Used by the
// storage Service to reconcile the local Manager with the
// replicated config. Same nil-safety and non-blocking rules as
// SetSchedulerChangeCallback.
func (f *FSM) SetStorageChangeCallback(cb func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.storageChange = cb
}

// SetSoulTuneChangeCallback registers a callback that fires after
// each FSM.Apply that touches BucketSoulTune. Used by the Adjuster
// to refresh its in-memory view when a remote node's mutation lands
// here via raft replication.
func (f *FSM) SetSoulTuneChangeCallback(cb func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.soulTuneChange = cb
}

// SetIntegrationSettingsChangeCallback registers a callback fired after each apply touching BucketIntegrationSettings.
func (f *FSM) SetIntegrationSettingsChangeCallback(cb func(id string)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.integrationSettingsChange = cb
}

// SetSelfTaughtChangeCallback registers a callback that fires after
// each FSM.Apply touching a self-taught bucket.
//
// Every node applies every committed entry, which is what makes this
// the right signal: the materialiser's input is raft state, so a
// filesystem watch on the cache it writes would only ever observe this
// node's own writes and never a skill taught somewhere else.
//
// Same contract as the callbacks above — it runs under f.mu, so it
// must not block or take a lock the mutator might hold across
// raft.Apply.
func (f *FSM) SetSelfTaughtChangeCallback(cb func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.selfTaughtChange = cb
}

// Store returns the underlying store. Intended for read-path code;
// writers go through raft.Apply, not through the store directly.
func (f *FSM) Store() *Store {
	return f.store
}

// Apply dispatches a replicated log entry. Errors are returned to
// the caller of raft.Apply via ApplyFuture.Response.
func (f *FSM) Apply(l *raft.Log) any {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.Failure(); err != nil {
		return err
	}

	// Already-applied entries are skipped, because THIS FSM'S STATE IS
	// DURABLE and hashicorp/raft does not assume that.
	//
	// raft replays the log from the last snapshot — index 1 when there
	// is no snapshot — on the premise that the FSM is either in memory
	// or has just been rebuilt by Restore. Ours is a bbolt file that
	// survived the restart already holding the final state, so replay
	// re-applies the whole of history on top of it: a PUT restores a
	// record's original value, and the later CLAIM that superseded it
	// then fails its CAS because the revision no longer matches, so the
	// newer state is never restored.
	//
	// The user-visible symptom was a one-shot "remind me in 30 seconds"
	// commitment firing again on every restart, for hours. It had been
	// marked done correctly, in raft, and the mark was undone by the
	// next boot replaying the PUT that created it.
	//
	// An entry that writes stores the index in the same bbolt
	// transaction (f.update, #508), so the index is never ahead of the
	// state, which would skip an entry that never landed, nor behind
	// it, where replaying a PUT would bump its revision a second time.
	// An entry that writes nothing advances the index separately; a
	// crash before that replays it, which changes nothing.
	//
	// Index 0 means "not from raft": raft's first log index is 1, so a
	// zero can only come from a direct call. Tests across this package
	// build a raft.Log by hand, and those must always apply — a guard
	// that swallowed them would turn the FSM into a silent no-op for
	// every caller that is not raft itself.
	if done, err := f.alreadyApplied(l.Index); done || err != nil {
		return err
	}

	var entry lobslawv1.LogEntry
	if err := proto.Unmarshal(l.Data, &entry); err != nil {
		return f.halt(l.Index, fmt.Errorf("unmarshal log entry: %w", err))
	}
	if err := validateLogEntrySupport(&entry); err != nil {
		return f.halt(l.Index, err)
	}
	if c := entry.GetUpgrade(); c != nil {
		if err := f.store.applyUpgrade(c, l.Index); err != nil {
			if errors.Is(err, ErrUpgradeConflict) {
				return cmp.Or(f.advanceOrHalt(l.Index), err)
			}
			return f.halt(l.Index, err)
		}
		f.lastAppliedMu.Lock()
		f.lastAppliedCached = false
		f.lastAppliedMu.Unlock()
		return nil
	}
	state, err := f.store.ContractState()
	if err != nil {
		return f.halt(l.Index, err)
	}
	if err := validateContractEntry(&entry, state); err != nil {
		return f.halt(l.Index, err)
	}
	// Advanced even when the apply below returns an error. A CAS that
	// legitimately loses is a decided outcome, not a retryable one:
	// raft has committed the entry, and replaying it would reach the
	// same verdict against the same state.
	// A storage failure is not decided: it halts without advancing, so the entry applies again after repair (#471).
	f.applyIndex, f.applyWrote = l.Index, false
	defer func() { f.applyIndex, f.applyWrote = 0, false }()
	// A legacy proposal can race activation. Reject it without halting a replica.
	result := any(ErrClaimConflict)
	if !sessionAppendNeedsExpectation(&entry, state) {
		result = f.applyOp(&entry)
	}
	if err, ok := result.(error); ok && errors.Is(err, ErrStorage) {
		return f.haltStorage(l.Index, err)
	}
	if l.Index != 0 && !f.applyWrote {
		if err := f.advanceOrHalt(l.Index); err != nil {
			return err
		}
	}

	// Fire change hooks if the touched bucket is one a subsystem
	// watches AND the apply itself succeeded (returning an error
	// leaves the store unchanged, so there's nothing to recompute).
	if err, ok := result.(error); !ok || err == nil {
		if bucket, _, berr := bucketAndPayload(&entry); berr == nil {
			switch bucket {
			case BucketScheduledTasks, BucketCommitments:
				if f.schedulerChange != nil {
					f.schedulerChange()
				}
			case BucketStorageMounts:
				if f.storageChange != nil {
					f.storageChange()
				}
			case BucketSoulTune:
				if f.soulTuneChange != nil {
					f.soulTuneChange()
				}
			case BucketIntegrationSettings:
				if f.integrationSettingsChange != nil {
					f.integrationSettingsChange(entry.Id)
				}
			case BucketSelfTaught, BucketSelfTaughtArchive:
				// Archive too: deactivating a skill moves it out of the
				// live bucket, and un-materialising it is as much a
				// change as writing it was.
				if f.selfTaughtChange != nil {
					f.selfTaughtChange()
				}
			}
		}
	}
	return result
}

func (f *FSM) applyOp(entry *lobslawv1.LogEntry) any {
	switch {
	case isReviewPayload(entry):
		return f.applyReviewState(entry)
	case entry.Op == lobslawv1.LogOp_LOG_OP_PUT:
		return f.applyPut(entry)
	case entry.Op == lobslawv1.LogOp_LOG_OP_DELETE:
		return f.applyDelete(entry)
	case entry.Op == lobslawv1.LogOp_LOG_OP_CLAIM:
		return f.applyClaim(entry)
	}
	return fmt.Errorf("unknown log op: %v", entry.Op)
}

func (f *FSM) applyPut(entry *lobslawv1.LogEntry) error {
	if p, ok := entry.Payload.(*lobslawv1.LogEntry_EmbedOutboxUpdate); ok {
		return f.applyEmbedOutbox(p.EmbedOutboxUpdate)
	}
	if p, ok := entry.Payload.(*lobslawv1.LogEntry_TaskRestart); ok {
		return f.applyTaskRestart(p.TaskRestart)
	}
	if p, ok := entry.Payload.(*lobslawv1.LogEntry_TaskAdmission); ok {
		return f.applyTaskAdmission(p.TaskAdmission)
	}
	if p, ok := entry.Payload.(*lobslawv1.LogEntry_ShareBatch); ok {
		return f.applyShareBatch(p.ShareBatch)
	}
	if p, ok := entry.Payload.(*lobslawv1.LogEntry_ArchiveBatch); ok {
		return f.applyArchiveBatch(p.ArchiveBatch)
	}
	// A session append is several writes across two buckets that must
	// land together — handled before the single-record path below.
	if p, ok := entry.Payload.(*lobslawv1.LogEntry_SessionAppend); ok {
		return f.applySessionAppend(p.SessionAppend)
	}
	bucket, payload, err := bucketAndPayload(entry)
	if err != nil {
		return err
	}
	if entry.Id == "" {
		return fmt.Errorf("PUT %s: empty id", bucket)
	}
	if err := f.checkBotWrite(entry.Id, entry.GetBot(), 0); err != nil {
		return err
	}
	if err := f.checkInboxCapacity(entry); err != nil {
		return err
	}
	if p, ok := payload.(*lobslawv1.CredentialRecord); ok {
		if err := f.credentialBoundary(entry.Id, p); err != nil {
			return err
		}
	}
	// Derived state is computed here rather than at each producer, so a
	// new write path can't forget it. Deterministic: same embedding, same
	// float ops in the same order, same result on every replica.
	if p, ok := payload.(*lobslawv1.VectorRecord); ok && p.Norm == 0 {
		p.Norm = norm(p.Embedding)
	}
	// Revision is FSM-assigned for the same reason: a producer that
	// forgets to bump it would silently disarm every conditional write
	// against that record. Deterministic — it is a function of what is
	// already in the store, so every replica computes the same value.
	if err := f.bumpRevision(bucket, entry.Id, payload); err != nil {
		return err
	}
	bytes, err := proto.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal %s payload: %w", bucket, err)
	}
	if bucket == BucketEpisodicRecords || bucket == BucketVectorRecords {
		return f.update(func(tx *bolt.Tx) error {
			return putArchiveValue(tx, f.store, bucket, entry.Id, bytes)
		})
	}
	// The record and its dispute index commit in one transaction, with the applied index (#508).
	return f.batch(func(b *StoreBatch) error {
		if err := b.Put(bucket, entry.Id, bytes); err != nil {
			return err
		}
		// A verdict that two memories disagree spans two buckets, for the
		// same reason a session append does: the log entry is the record,
		// and the index is how recall finds it without scanning the log on
		// every turn. Written here so no producer can write one without
		// the other — the previous version of this feature wrote its
		// verdicts somewhere nothing read, and was indistinguishable from
		// working.
		if p, ok := payload.(*lobslawv1.ConsolidationRecord); ok {
			return indexDispute(b, p)
		}
		return nil
	})
}

// indexDispute points each disputed memory at the verdict about it.
//
// Only the verdicts a reader can act on: a merge has already replaced
// its sources, and keep-distinct is a decision that there is nothing
// to say.
func indexDispute(b *StoreBatch, rec *lobslawv1.ConsolidationRecord) error {
	switch rec.GetVerdict() {
	case string(VerdictConflict), string(VerdictSupersedes):
	default:
		return nil
	}
	for _, sid := range rec.GetSourceIds() {
		if sid == "" {
			continue
		}
		if err := b.Put(BucketDisputes, sid+"/"+rec.GetId(), []byte(rec.GetId())); err != nil {
			return err
		}
	}
	return nil
}

// bumpRevision sets payload's revision to one past what is stored,
// for the record types that carry one. Everything else is untouched.
func (f *FSM) bumpRevision(bucket, id string, payload proto.Message) error {
	if _, carries := revisionOf(payload); !carries {
		return nil
	}
	current, err := f.currentRevision(bucket, id)
	if err != nil {
		return err
	}
	setRevision(payload, current+1)
	return nil
}

// revisionOf and setRevision are a type switch rather than an
// interface because protoc-gen-go emits getters but no setters.
func revisionOf(m proto.Message) (uint64, bool) {
	switch p := m.(type) {
	case *lobslawv1.IntegrationStateRecord:
		return p.Revision, true
	case *lobslawv1.CredentialRecord:
		return p.Revision, true
	case *lobslawv1.SoulTuneRecord:
		return p.Revision, true
	case *lobslawv1.ScheduledTaskRecord:
		return p.Revision, true
	case *lobslawv1.AgentCommitment:
		return p.Revision, true
	case *lobslawv1.SessionLease:
		return p.Revision, true
	case *lobslawv1.PromptRecord:
		return p.Revision, true
	case *lobslawv1.PinnedMemory:
		return p.Revision, true
	case *lobslawv1.SelfTaughtRecord:
		return p.Revision, true
	case *lobslawv1.TaskApprovalRecord:
		return p.Revision, true
	case *lobslawv1.SessionGrant:
		return p.Revision, true
	case *lobslawv1.SkillRecord:
		return p.Revision, true
	case *lobslawv1.SkillBlob:
		return p.Revision, true
	case *lobslawv1.BotRecord:
		return p.Revision, true
	case *lobslawv1.GroupRecord:
		return p.Revision, true
	case *lobslawv1.BotInboxItem:
		return p.Revision, true
	default:
		return 0, false
	}
}

func setRevision(m proto.Message, rev uint64) {
	switch p := m.(type) {
	case *lobslawv1.IntegrationStateRecord:
		p.Revision = rev
	case *lobslawv1.CredentialRecord:
		p.Revision = rev
	case *lobslawv1.SoulTuneRecord:
		p.Revision = rev
	case *lobslawv1.ScheduledTaskRecord:
		p.Revision = rev
	case *lobslawv1.AgentCommitment:
		p.Revision = rev
	case *lobslawv1.SessionLease:
		p.Revision = rev
	case *lobslawv1.PromptRecord:
		p.Revision = rev
	case *lobslawv1.PinnedMemory:
		p.Revision = rev
	case *lobslawv1.SelfTaughtRecord:
		p.Revision = rev
	case *lobslawv1.TaskApprovalRecord:
		p.Revision = rev
	case *lobslawv1.SessionGrant:
		p.Revision = rev
	case *lobslawv1.SkillRecord:
		p.Revision = rev
	case *lobslawv1.SkillBlob:
		p.Revision = rev
	case *lobslawv1.BotRecord:
		p.Revision = rev
	case *lobslawv1.GroupRecord:
		p.Revision = rev
	case *lobslawv1.BotInboxItem:
		p.Revision = rev
	}
}

// currentRevision reads the stored revision for a key. A missing
// record is revision 0, so the first write lands on 1 — and a caller
// can never legitimately claim to have read revision 0, which keeps
// "I read nothing" from passing as "I read the current state".
func (f *FSM) currentRevision(bucket, id string) (uint64, error) {
	raw, err := f.store.Get(bucket, id)
	if errors.Is(err, ErrStorage) {
		return 0, err
	}
	if err != nil {
		return 0, nil //nolint:nilerr // absent record = revision 0
	}
	existing, err := decodeClaimable(bucket, raw)
	if err != nil {
		return 0, fmt.Errorf("read current revision of %s/%s: %w", bucket, id, err)
	}
	return existing.GetRevision(), nil
}

func (f *FSM) applyDelete(entry *lobslawv1.LogEntry) error {
	bucket, payload, err := bucketAndPayload(entry)
	if err != nil {
		// DELETE is allowed to carry just the id + a typed discriminator
		// in payload (to know which bucket). If payload is absent, reject.
		return err
	}
	if entry.Id == "" {
		return fmt.Errorf("DELETE %s: empty id", bucket)
	}
	if bucket == BucketBotInbox && entry.ExpectedRevision != nil {
		raw, err := f.store.Get(bucket, entry.Id)
		if err != nil {
			return orStorage(err, ErrClaimConflict)
		}
		var item lobslawv1.BotInboxItem
		if err := proto.Unmarshal(raw, &item); err != nil {
			return err
		}
		if item.GetRevision() != entry.GetExpectedRevision() || !isTerminalInbox(item.GetStatus()) {
			return ErrClaimConflict
		}
	}
	if p, ok := payload.(*lobslawv1.CredentialRecord); ok {
		if err := f.credentialBoundary(entry.Id, p); err != nil {
			return err
		}
	}
	// Deleting a session must also drop its transcript, else the
	// message records are orphaned in their bucket forever — nothing
	// else knows the key range. The prefix scan reads only committed
	// store state, so it replays identically.
	if bucket == BucketSessions {
		return f.purgeSession(entry.Id)
	}
	return f.delete(bucket, entry.Id)
}

// applySessionAppend writes one turn atomically-in-effect: evictions
// first, then message bodies, then the index record last.
//
// The index record goes last on purpose. It is the only thing that
// advertises the retained range, so a crash midway through leaves
// messages that no reader will look at (harmless, reclaimed by the
// next trim) rather than an index promising messages that aren't
// there (a torn read).
// The batch now rolls back on failure, preventing the partial state described above.
func (f *FSM) applySessionAppend(rec *lobslawv1.SessionAppendRecord) error {
	if rec == nil || rec.Session == nil {
		return fmt.Errorf("PUT %s: session append missing index record", BucketSessions)
	}
	if rec.Session.Id == "" {
		return fmt.Errorf("PUT %s: empty session id", BucketSessions)
	}
	return f.batch(func(batch *StoreBatch) error {
		if err := checkSessionAppend(batch, rec); err != nil {
			return err
		}
		for _, key := range rec.EvictKeys {
			if err := batch.Delete(BucketSessionMessages, key); err != nil {
				return fmt.Errorf("evict %s/%s: %w", BucketSessionMessages, key, err)
			}
		}
		for _, msg := range rec.Messages {
			if msg == nil {
				continue
			}
			key := sessionMessageKey(rec.Session.Id, msg.Seq)
			bytes, err := proto.Marshal(msg)
			if err != nil {
				return fmt.Errorf("marshal session message %s: %w", key, err)
			}
			if err := batch.Put(BucketSessionMessages, key, bytes); err != nil {
				return fmt.Errorf("put %s/%s: %w", BucketSessionMessages, key, err)
			}
		}
		bytes, err := proto.Marshal(rec.Session)
		if err != nil {
			return fmt.Errorf("marshal session %s: %w", rec.Session.Id, err)
		}
		return batch.Put(BucketSessions, rec.Session.Id, bytes)
	})
}

// Check the snapshot in the transaction that will publish the replacement index and rows.
func checkSessionAppend(batch *StoreBatch, rec *lobslawv1.SessionAppendRecord) error {
	expected := rec.ExpectedSession
	raw := batch.tx.Bucket([]byte(BucketSessions)).Get([]byte(rec.Session.Id))
	if raw == nil {
		if expected != nil && !proto.Equal(expected, &lobslawv1.SessionRecord{}) {
			return ErrClaimConflict
		}
		return nil
	}
	data, err := batch.store.openStored(nil, raw)
	if err != nil {
		return fmt.Errorf("%w: read current session: %w", ErrStorage, err)
	}
	var current lobslawv1.SessionRecord
	if err := proto.Unmarshal(data, &current); err != nil {
		return fmt.Errorf("%w: decode current session: %w", ErrStorage, err)
	}
	if expected != nil && !proto.Equal(expected, &current) {
		return ErrClaimConflict
	}
	rec.Session.UntrustedExposure = current.UntrustedExposure || rec.Session.UntrustedExposure
	rec.Session.ConnectorProvenance = turn.CombineProvenance(current.ConnectorProvenance, rec.Session.ConnectorProvenance)
	return nil
}

// purgeSession drops a session's index record and every message in
// its key range.
func (f *FSM) purgeSession(sessionID string) error {
	return f.batch(func(batch *StoreBatch) error {
		if err := batch.DeletePrefix(BucketSessionMessages, sessionMessagePrefix(sessionID)); err != nil {
			return err
		}
		return batch.Delete(BucketSessions, sessionID)
	})
}

func checkCredentialClaim(raw []byte, getErr error, next *lobslawv1.CredentialRecord) error {
	// A credential CLAIM can only modify the same existing account generation.
	// A delete/recreate may reset the revision; it must not admit an old claim.
	if getErr != nil {
		return fmt.Errorf("%w: credential unavailable", ErrClaimConflict)
	}
	var current lobslawv1.CredentialRecord
	if err := proto.Unmarshal(raw, &current); err != nil {
		return err
	}
	if current.Generation != next.Generation || current.Owner != next.Owner || current.Connector != next.Connector {
		return fmt.Errorf("%w: credential replaced", ErrClaimConflict)
	}
	return nil
}

func (f *FSM) checkIntegrationStateCapacity(owner string) error {
	count, owned := 0, 0
	if err := f.store.ForEach(BucketIntegrationState, func(_ string, b []byte) error {
		var r lobslawv1.IntegrationStateRecord
		if err := proto.Unmarshal(b, &r); err != nil {
			return err
		}
		count++
		if r.Owner == owner {
			owned++
		}
		return nil
	}); err != nil {
		return err
	}
	if count >= 10000 || owned >= 100 {
		return fmt.Errorf("integration state limit reached; wait for expiry cleanup")
	}
	return nil
}

// applyClaim is the CAS primitive: the write goes through only when
// the record's current claimed_by field matches entry.ExpectedClaimer.
//
// **CRITICAL: this MUST be deterministic.** It runs both for live
// raft.Apply calls (during normal operation) AND during raft log
// replay at restart (which can happen hours/days/weeks after the
// original entry was written). Any time-dependent logic — like
// "an expired claim counts as unclaimed" — produces different
// results between the original apply and the replay, silently
// dropping writes during replay. This was the source of the
// "commitment fires on every restart" bug: the original mark-done
// CLAIM was applied successfully on the leader (where the prior
// claim was still fresh), but on replay the prior claim looked
// expired, so the CAS failed, the mark-done payload was dropped,
// and the FSM stayed at Status=pending after every replay.
//
// The "claim expiry" semantics (a crashed node's abandoned record
// becomes available to a new claimer) belong at the SCHEDULER
// scan layer, NOT here. The scheduler's own extractClaimer in
// internal/scheduler/scheduler.go is the right place — it runs
// only at scan time on the leader and uses time.Now() correctly.
//
// Only buckets listed in claimableBucket support CLAIM; other payloads
// are rejected rather than silently bypassing compare-and-swap semantics.
func (f *FSM) applyClaim(entry *lobslawv1.LogEntry) error {
	if rec := entry.GetSelfTaught(); rec != nil && rec.State == lobslawv1.SelfTaughtState_SELF_TAUGHT_STATE_ARCHIVED {
		return f.applyReviewedArchive(entry, rec)
	}
	bucket, newPayload, err := bucketAndPayload(entry)
	if err != nil {
		return err
	}
	if entry.Id == "" {
		return fmt.Errorf("CLAIM %s: empty id", bucket)
	}
	if !claimableBucket(bucket) {
		return fmt.Errorf("CLAIM %s: bucket does not support claim semantics", bucket)
	}

	// A CLAIM without an expected revision is refused rather than
	// treated as unconditional. A uint64 whose zero value means "no
	// check" would hand the unsafe behaviour to anyone who forgot the
	// field, which is the shape of bug this codebase has already paid
	// for once (scopeFilter="" meaning "everything").
	if entry.ExpectedRevision == nil {
		return fmt.Errorf("CLAIM %s/%s: expected_revision is required; "+
			"a conditional write with no condition is not a claim", bucket, entry.Id)
	}
	expectedRev := entry.GetExpectedRevision()

	raw, getErr := f.store.Get(bucket, entry.Id)
	// A local read failure is not "missing": it would decide the CAS differently on this replica alone.
	if errors.Is(getErr, ErrStorage) {
		return getErr
	}
	if bucket == BucketIntegrationState && getErr != nil {
		if !IsCredentialNotFound(getErr) {
			return getErr
		}
		if err := f.checkIntegrationStateCapacity(newPayload.(*lobslawv1.IntegrationStateRecord).Owner); err != nil {
			return err
		}
	}
	if bucket == BucketCredentials {
		if err := checkCredentialClaim(raw, getErr, newPayload.(*lobslawv1.CredentialRecord)); err != nil {
			return err
		}
	}
	if getErr != nil {
		if entry.ExpectedClaimer != "" {
			return fmt.Errorf("CLAIM %s/%s: record missing, expected prior claimer %q",
				bucket, entry.Id, entry.ExpectedClaimer)
		}
		if expectedRev != 0 {
			return fmt.Errorf("%w: %s/%s record missing, expected revision %d",
				ErrClaimConflict, bucket, entry.Id, expectedRev)
		}
	} else {
		current, err := decodeClaimable(bucket, raw)
		if err != nil {
			return fmt.Errorf("CLAIM %s/%s: inspect current: %w", bucket, entry.Id, err)
		}
		// Revision first: it subsumes the claimer check and gives the
		// more useful error. claimed_by alone cannot distinguish
		// "nobody holds this" from "somebody held it, finished, and
		// released it" — so a claimer working from a read taken before
		// that whole cycle would pass the claimer check, re-fire the
		// work, and write its stale copy back over the completion.
		if current.GetRevision() != expectedRev {
			return fmt.Errorf("%w: %s/%s stale read, expected revision %d current %d",
				ErrClaimConflict, bucket, entry.Id, expectedRev, current.GetRevision())
		}
		if current.GetClaimedBy() != entry.ExpectedClaimer {
			return fmt.Errorf("%w: %s/%s expected=%q current=%q",
				ErrClaimConflict, bucket, entry.Id, entry.ExpectedClaimer, current.GetClaimedBy())
		}
	}

	if err := f.checkBotWrite(entry.Id, entry.GetBot(), entry.GetBotGroupLimit()); err != nil {
		return err
	}
	if err := f.checkInboxCapacity(entry); err != nil {
		return err
	}
	// The claimer's payload is written wholesale, which is only safe
	// because the revision check above proved it was built from the
	// current record.
	setRevision(newPayload, expectedRev+1)

	bytes, err := proto.Marshal(newPayload)
	if err != nil {
		return fmt.Errorf("marshal %s payload: %w", bucket, err)
	}
	if item := entry.GetBotInbox(); expectedRev == 0 && isReviewInbox(item) {
		return f.admitReviewInbox(entry.Id, bytes)
	}
	if item, ok := newPayload.(*lobslawv1.BotInboxItem); ok &&
		(item.GetStatus() == lobslawv1.InboxStatus_INBOX_STATUS_DONE || item.GetStatus() == lobslawv1.InboxStatus_INBOX_STATUS_FAILED) &&
		item.GetKind() != lobslawv1.InboxKind_INBOX_KIND_ANSWER && strings.HasPrefix(item.GetSender(), "bot:") {
		return f.putInboxResult(entry.Id, bytes, item)
	}
	return f.put(bucket, entry.Id, bytes)
}

// Completion and its return receipt share the original claim's Raft transaction.
// The receipt is terminal: delivering a result must not start another task loop.
func (f *FSM) putInboxResult(key string, raw []byte, item *lobslawv1.BotInboxItem) error {
	body := item.GetResult()
	if body == "" {
		body = item.GetError()
	}
	if body == "" {
		body = "completed without a reply"
	}
	result := &lobslawv1.BotInboxItem{
		Id: item.GetId() + "-result", Recipient: strings.TrimPrefix(item.GetSender(), "bot:"),
		Sender: "bot:" + item.GetRecipient(), Kind: lobslawv1.InboxKind_INBOX_KIND_ANSWER,
		Subject: item.GetSubject(), Body: body, Result: body, Error: item.GetError(),
		CorrelationId: item.GetId(), Status: item.GetStatus(),
		WorkRestrictions:   item.WorkRestrictions,
		SharedConversation: item.SharedConversation,
		TaskId:             item.GetTaskId(), RequestedBy: item.GetRequestedBy(),
		CreatedAt: item.GetCompletedAt(), CompletedAt: item.GetCompletedAt(), Revision: 1,
	}
	resultRaw, err := proto.Marshal(result)
	if err != nil {
		return fmt.Errorf("marshal inbox result: %w", err)
	}
	sealed, err := f.store.cipher.Seal(raw)
	if err != nil {
		return fmt.Errorf("seal inbox completion: %w", err)
	}
	resultSealed, err := f.store.cipher.Seal(resultRaw)
	if err != nil {
		return fmt.Errorf("seal inbox result: %w", err)
	}
	return f.update(func(tx *bolt.Tx) error {
		if err := f.store.updateInboxActivity(tx, key, raw); err != nil {
			return err
		}
		if err := f.store.updateInboxActivity(tx, inboxKey(result.GetRecipient(), result.GetId()), resultRaw); err != nil {
			return err
		}
		bucket := tx.Bucket([]byte(BucketBotInbox))
		if bucket == nil {
			return errors.New("inbox bucket missing")
		}
		if err := bucket.Put([]byte(key), sealed); err != nil {
			return err
		}
		return bucket.Put([]byte(inboxKey(result.GetRecipient(), result.GetId())), resultSealed)
	})
}

// claimable is the shape shared by the records that support CLAIM.
// Getters only — see setRevision for why writes use a type switch.
type claimable interface {
	GetClaimedBy() string
	GetRevision() uint64
}

// decodeClaimable unmarshals a stored record from a claim-bearing
// bucket. Refusing other buckets here is what keeps CAS semantics
// from being silently requested against a record that has no claim
// or revision to compare.
//
// The values it returns are exact: claimed_by is NOT reinterpreted
// against claim_expires_at. Expiry is wall-clock, and the FSM must
// produce the same result on every replica and on every replay, so
// "an expired claim counts as unclaimed" belongs at the scheduler
// scan layer. A node taking over a dead holder's claim passes that
// holder's id as expected_claimer.
func decodeClaimable(bucket string, raw []byte) (claimable, error) {
	switch bucket {
	case BucketIntegrationState, BucketIntegrationSettings:
		return decodeClaimRecord(raw, &lobslawv1.IntegrationStateRecord{})
	case BucketCredentials:
		return decodeClaimRecord(raw, &lobslawv1.CredentialRecord{})
	case BucketSoulTune:
		return decodeClaimRecord(raw, &lobslawv1.SoulTuneRecord{})
	case BucketBots:
		return decodeClaimRecord(raw, &lobslawv1.BotRecord{})
	case BucketGroups:
		return decodeClaimRecord(raw, &lobslawv1.GroupRecord{})
	case BucketBotInbox:
		return decodeClaimRecord(raw, &lobslawv1.BotInboxItem{})

	case BucketScheduledTasks:
		return decodeClaimRecord(raw, &lobslawv1.ScheduledTaskRecord{})
	case BucketCommitments:
		return decodeClaimRecord(raw, &lobslawv1.AgentCommitment{})
	case BucketSessionLeases:
		return decodeClaimRecord(raw, &lobslawv1.SessionLease{})
	case BucketEnrolments:
		return decodeClaimRecord(raw, &lobslawv1.EnrolmentRecord{})
	case BucketTaskApprovals:
		return decodeClaimRecord(raw, &lobslawv1.TaskApprovalRecord{})
	case BucketPrompts:
		return decodeClaimRecord(raw, &lobslawv1.PromptRecord{})
	case BucketPinned:
		return decodeClaimRecord(raw, &lobslawv1.PinnedMemory{})
	case BucketSelfTaught:
		return decodeClaimRecord(raw, &lobslawv1.SelfTaughtRecord{})
	case BucketSessionGrants:
		return decodeClaimRecord(raw, &lobslawv1.SessionGrant{})
	case BucketSkills:
		return decodeClaimRecord(raw, &lobslawv1.SkillRecord{})
	case BucketSkillBlobs:
		return decodeClaimRecord(raw, &lobslawv1.SkillBlob{})
	default:
		return nil, fmt.Errorf("bucket %q not claimable", bucket)
	}
}

// claimableBucket reports whether CLAIM semantics apply. Kept beside
// decodeClaimable so the two lists cannot drift: a bucket accepted
// here but not decodable there would pass the op check and then fail
// mid-apply.
func claimableBucket(bucket string) bool {
	switch bucket {
	case BucketIntegrationState, BucketIntegrationSettings, BucketTaskApprovals, BucketCredentials, BucketScheduledTasks, BucketCommitments, BucketSessionLeases, BucketPrompts, BucketPinned,
		BucketSelfTaught, BucketSessionGrants, BucketSkills, BucketSkillBlobs, BucketEnrolments, BucketSoulTune,
		BucketBots, BucketGroups, BucketBotInbox:
		return true
	default:
		return false
	}
}

// BucketAndPayload is the exported form, for callers outside the FSM
// that need the same record-type-to-bucket mapping — the rebind path
// writes records it decoded from one bucket back into it, and a second
// copy of this switch would be a second authority for where each
// record type lives.
func BucketAndPayload(entry *lobslawv1.LogEntry) (string, proto.Message, error) {
	return bucketAndPayload(entry)
}

// bucketAndPayload maps a LogEntry's payload oneof to its bucket name
// and the concrete proto.Message. Adding a new record type requires
// wiring it both here and in buckets.go.
func bucketAndPayload(entry *lobslawv1.LogEntry) (string, proto.Message, error) {
	switch p := entry.Payload.(type) {
	case *lobslawv1.LogEntry_PolicyRule:
		return BucketPolicyRules, p.PolicyRule, nil
	case *lobslawv1.LogEntry_ScheduledTask:
		return BucketScheduledTasks, p.ScheduledTask, nil
	case *lobslawv1.LogEntry_Commitment:
		return BucketCommitments, p.Commitment, nil
	case *lobslawv1.LogEntry_AuditEntry:
		return BucketAuditEntries, p.AuditEntry, nil
	case *lobslawv1.LogEntry_VectorRecord:
		return BucketVectorRecords, p.VectorRecord, nil
	case *lobslawv1.LogEntry_EpisodicRecord:
		return BucketEpisodicRecords, p.EpisodicRecord, nil
	case *lobslawv1.LogEntry_StorageMount:
		return BucketStorageMounts, p.StorageMount, nil
	case *lobslawv1.LogEntry_ChannelState:
		return BucketChannelState, p.ChannelState, nil
	case *lobslawv1.LogEntry_SoulTune:
		return BucketSoulTune, p.SoulTune, nil
	case *lobslawv1.LogEntry_IntegrationSettings:
		return BucketIntegrationSettings, p.IntegrationSettings, nil
	case *lobslawv1.LogEntry_IntegrationState:
		return BucketIntegrationState, p.IntegrationState, nil
	case *lobslawv1.LogEntry_Credential:
		return BucketCredentials, p.Credential, nil
	case *lobslawv1.LogEntry_UserPrefs:
		return BucketUserPrefs, p.UserPrefs, nil
	case *lobslawv1.LogEntry_SessionAppend:
		// Payload spans two buckets; the index bucket is the one
		// callers key off (change hooks, delete routing). The actual
		// write is applySessionAppend, not the generic put path.
		return BucketSessions, p.SessionAppend, nil
	case *lobslawv1.LogEntry_Session:
		return BucketSessions, p.Session, nil
	case *lobslawv1.LogEntry_SessionLease:
		return BucketSessionLeases, p.SessionLease, nil
	case *lobslawv1.LogEntry_TaskApproval:
		return BucketTaskApprovals, p.TaskApproval, nil
	case *lobslawv1.LogEntry_Prompt:
		return BucketPrompts, p.Prompt, nil
	case *lobslawv1.LogEntry_Consolidation:
		return BucketConsolidations, p.Consolidation, nil
	case *lobslawv1.LogEntry_Pinned:
		return BucketPinned, p.Pinned, nil
	case *lobslawv1.LogEntry_SelfTaught:
		// State decides the bucket, because "archived" has to be a
		// place things move TO rather than a filter over the live set
		// — that is what makes "show me what it stopped using" a scan
		// rather than a predicate, and what stops an archived artefact
		// being one bad filter away from loading again.
		if p.SelfTaught.GetState() == lobslawv1.SelfTaughtState_SELF_TAUGHT_STATE_ARCHIVED {
			return BucketSelfTaughtArchive, p.SelfTaught, nil
		}
		return BucketSelfTaught, p.SelfTaught, nil
	case *lobslawv1.LogEntry_SelfTaughtUsage:
		return BucketSelfTaughtUsage, p.SelfTaughtUsage, nil
	case *lobslawv1.LogEntry_SelfTaughtHistory:
		return BucketSelfTaughtHistory, p.SelfTaughtHistory, nil
	case *lobslawv1.LogEntry_SessionGrant:
		return BucketSessionGrants, p.SessionGrant, nil
	case *lobslawv1.LogEntry_Skill:
		return BucketSkills, p.Skill, nil
	case *lobslawv1.LogEntry_SkillBlob:
		return BucketSkillBlobs, p.SkillBlob, nil
	case *lobslawv1.LogEntry_Enrolment:
		return BucketEnrolments, p.Enrolment, nil
	case nil:
		return "", nil, fmt.Errorf("log entry has no payload")
	default:
		return teamBucketAndPayload(entry)
	}
}

func decodeClaimRecord(raw []byte, record interface {
	proto.Message
	claimable
}) (claimable, error) {
	if err := proto.Unmarshal(raw, record); err != nil {
		return nil, err
	}
	return record, nil
}

func teamBucketAndPayload(entry *lobslawv1.LogEntry) (string, proto.Message, error) {
	switch p := entry.Payload.(type) {
	case *lobslawv1.LogEntry_Bot:
		return BucketBots, p.Bot, nil
	case *lobslawv1.LogEntry_Group:
		return BucketGroups, p.Group, nil
	case *lobslawv1.LogEntry_BotInbox:
		return BucketBotInbox, p.BotInbox, nil
	default:
		if bucket, payload, ok := reviewBucketAndPayload(entry); ok {
			return bucket, payload, nil
		}
		return "", nil, fmt.Errorf("unknown log entry payload type: %T", p)
	}
}

// Snapshot returns a raft.FSMSnapshot that writes the entire state.db
// via bbolt's Tx.WriteTo. The snapshot is a self-consistent point-in-
// time dump at the transaction boundary.
func (f *FSM) Snapshot() (raft.FSMSnapshot, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if err := f.Failure(); err != nil {
		return nil, err
	}
	// Capture under the FSM lock: Persist runs later and must not include a
	// contract activation newer than Raft's snapshot index. A private file
	// avoids pinning a bbolt read transaction across subsequent writes/remaps.
	image, err := os.CreateTemp(filepath.Dir(f.store.path), ".raft-snapshot-*")
	if err != nil {
		return nil, err
	}
	if err := f.store.WriteSnapshot(image); err != nil {
		_ = image.Close()
		_ = os.Remove(image.Name())
		return nil, err
	}
	if _, err := image.Seek(0, io.SeekStart); err != nil {
		_ = image.Close()
		_ = os.Remove(image.Name())
		return nil, err
	}
	return &snapshot{store: f.store, fsm: f, image: image}, nil
}

// Restore replaces state.db's contents with the bbolt dump read from
// rc. The Store rotates its internal *bolt.DB in place — outside
// references to *Store remain valid (policy engine, scheduler,
// services all hold the same *Store and continue to work without
// re-wiring).
func (f *FSM) Restore(rc io.ReadCloser) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	defer func() { _ = rc.Close() }()
	if cb := f.integrationSettingsChange; cb != nil {
		defer func() { cb("") }()
	}

	if err := f.Failure(); err != nil {
		return err
	}
	if err := f.store.RestoreFromSnapshot(rc); err != nil {
		return err
	}
	// The snapshot is a whole-database copy, so it carries the
	// last-applied index that was current when it was taken. Dropping
	// the cache makes the next read pick that up rather than a value
	// belonging to the state we just replaced.
	f.lastAppliedMu.Lock()
	f.lastAppliedCached = false
	f.lastAppliedMu.Unlock()
	return nil
}

// lastApplied is the highest raft index this FSM has applied, read
// through a cache because Apply consults it on every entry.
func (f *FSM) lastApplied() uint64 {
	idx, _ := f.loadLastApplied()
	return idx
}

// loadLastApplied reads the stored index once; an unreadable or malformed one is ErrStorage, not zero (#508).
func (f *FSM) loadLastApplied() (uint64, error) {
	f.lastAppliedMu.Lock()
	defer f.lastAppliedMu.Unlock()
	if f.lastAppliedCached {
		return f.lastAppliedIdx, nil
	}
	raw, err := f.store.Get(BucketRaftMeta, KeyLastAppliedIndex)
	switch {
	case errors.Is(err, types.ErrNotFound):
		// Absent on a store written before this existed. Zero replays
		// everything once, exactly as before, and the entries then
		// record their own index — so an existing deployment repairs
		// itself on the first boot rather than needing a migration.
		f.lastAppliedIdx = 0
	case err != nil:
		return 0, fmt.Errorf("%w: read applied index: %w", ErrStorage, err)
	case len(raw) != 8:
		return 0, fmt.Errorf("%w: applied index is %d bytes, want 8", ErrStorage, len(raw))
	default:
		f.lastAppliedIdx = binary.BigEndian.Uint64(raw)
	}
	f.lastAppliedCached = true
	return f.lastAppliedIdx, nil
}

// alreadyApplied reports a raft entry at or below the stored index; an unreadable index halts.
func (f *FSM) alreadyApplied(idx uint64) (bool, error) {
	if idx == 0 {
		return false, nil
	}
	applied, err := f.loadLastApplied()
	if err != nil {
		return false, f.haltStorage(idx, err)
	}
	return idx <= applied, nil
}

// advanceOrHalt stores the index for an entry that wrote nothing, halting if the disk refuses it.
func (f *FSM) advanceOrHalt(idx uint64) error {
	if err := f.setLastApplied(idx); err != nil {
		return f.haltStorage(idx, err)
	}
	return nil
}

func (f *FSM) setLastApplied(idx uint64) error {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], idx)
	// Only entries that wrote nothing reach here; a disk that refuses even this halts, like any other refused write.
	if err := f.store.update(func(tx *bolt.Tx) error {
		return (&StoreBatch{store: f.store, tx: tx}).Put(BucketRaftMeta, KeyLastAppliedIndex, buf[:])
	}); err != nil {
		return err
	}
	f.cacheLastApplied(idx)
	return nil
}

func (f *FSM) cacheLastApplied(idx uint64) {
	f.lastAppliedMu.Lock()
	f.lastAppliedIdx = idx
	f.lastAppliedCached = true
	f.lastAppliedMu.Unlock()
}

// orStorage passes a local store failure through to the halt and maps any other read error to fallback.
func orStorage(err, fallback error) error {
	if errors.Is(err, ErrStorage) {
		return err
	}
	return fallback
}

// errSecondApplyWrite guards the single-transaction rule: a second write would land after the index was stored.
var errSecondApplyWrite = errors.New("memory FSM: an apply made a second write transaction")

// update runs an apply's write transaction and stores the applied index in it, so a replay never repeats a committed write (#508).
func (f *FSM) update(fn func(*bolt.Tx) error) error {
	if f.applyWrote {
		return errSecondApplyWrite
	}
	idx := f.applyIndex
	err := f.store.update(func(tx *bolt.Tx) error {
		if err := fn(tx); err != nil {
			return err
		}
		if idx == 0 {
			return nil
		}
		var buf [8]byte
		binary.BigEndian.PutUint64(buf[:], idx)
		return (&StoreBatch{store: f.store, tx: tx}).Put(BucketRaftMeta, KeyLastAppliedIndex, buf[:])
	})
	if err == nil && idx != 0 {
		f.applyWrote = true
		f.cacheLastApplied(idx)
	}
	return err
}

func (f *FSM) batch(fn func(*StoreBatch) error) error {
	return f.update(func(tx *bolt.Tx) error { return fn(&StoreBatch{store: f.store, tx: tx}) })
}

func (f *FSM) put(bucket, key string, value []byte) error {
	return f.batch(func(b *StoreBatch) error { return b.Put(bucket, key, value) })
}

func (f *FSM) delete(bucket, key string) error {
	return f.batch(func(b *StoreBatch) error { return b.Delete(bucket, key) })
}

// snapshot is the per-Snapshot() state captured for raft's async
// Persist call.
type snapshot struct {
	image   *os.File
	release sync.Once
	fsm     *FSM
	store   *Store
}

// Persist writes the snapshot bytes to sink. Called by raft on its
// own goroutine; the underlying store must remain safe to read from
// concurrent Apply calls (bbolt handles this via Tx read isolation).
func (s *snapshot) Persist(sink raft.SnapshotSink) error {
	if s.fsm != nil {
		if err := s.fsm.Failure(); err != nil {
			_ = sink.Cancel()
			return err
		}
	}

	if err := s.write(sink); err != nil {
		_ = sink.Cancel()
		return err
	}
	// Serialize publication with the failure latch, without blocking Apply
	// during the potentially long snapshot copy.
	if s.fsm != nil {
		s.fsm.mu.RLock()
		defer s.fsm.mu.RUnlock()
		if err := s.fsm.Failure(); err != nil {
			_ = sink.Cancel()
			return err
		}
	}
	return sink.Close()
}

// Release removes the private captured image once Raft is done with it.
func (s *snapshot) Release() {
	s.release.Do(func() {
		if s.image != nil {
			_ = s.image.Close()
			_ = os.Remove(s.image.Name())
		}
	})
}
func (s *snapshot) write(w io.Writer) error {
	if s.image == nil {
		return s.store.WriteSnapshot(w)
	}
	_, err := io.Copy(struct{ io.Writer }{w}, s.image)
	return err
}

// Ownership and connector binding cannot change at a reused credential key.
// Enforced during deterministic application, including stale follower proposals.
func (f *FSM) credentialBoundary(id string, next *lobslawv1.CredentialRecord) error {
	raw, err := f.store.Get(BucketCredentials, id)
	if IsCredentialNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var current lobslawv1.CredentialRecord
	if err := proto.Unmarshal(raw, &current); err != nil {
		return err
	}
	if current.Owner != next.Owner || current.Connector != next.Connector {
		return fmt.Errorf("credential ownership boundary changed")
	}
	return nil
}
