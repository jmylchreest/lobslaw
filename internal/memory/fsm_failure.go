package memory

import (
	"errors"
	"fmt"
	"slices"

	"github.com/jmylchreest/lobslaw/internal/dataformat"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// ErrFSMUnsupported marks an entry this binary cannot safely interpret.
var ErrFSMUnsupported = errors.New("memory FSM cannot interpret committed entry")

type fsmFailure struct{ err error }

// Failed closes when application must stop. A nil FSM disables select cases.
func (f *FSM) Failed() <-chan struct{} {
	if f == nil {
		return nil
	}
	return f.failed
}

// Failure reports the first terminal apply error.
func (f *FSM) Failure() error {
	if f == nil {
		return nil
	}
	if failure := f.failure.Load(); failure != nil {
		return failure.err
	}
	return nil
}

// halt runs under f.mu. Never wait for Raft shutdown from its apply goroutine.
func (f *FSM) halt(index uint64, cause error) error {
	return f.haltWith(fmt.Errorf("%w at index %d: %w; upgrade or repair the node before restarting", ErrFSMUnsupported, index, cause))
}

// haltStorage stops application at an entry that could not be stored; the checkpoint stays behind it.
func (f *FSM) haltStorage(index uint64, cause error) error {
	return f.haltWith(fmt.Errorf("memory FSM could not store committed entry at index %d: %w; fix the storage and restart the node", index, cause))
}

// haltWith records the terminal error and signals Failed; every halt reason goes through it.
func (f *FSM) haltWith(err error) error {
	f.failure.Store(&fsmFailure{err: err})
	close(f.failed)
	return err
}

// Check support before mutation. Unknown optional protobuf fields on known
// payloads remain compatible; an unknown oneof variant decodes with no payload.
func validateLogEntrySupport(entry *lobslawv1.LogEntry) error {
	if entry.SchemaVersion > dataformat.LogVersion {
		return fmt.Errorf("unsupported log schema %d", entry.SchemaVersion)
	}
	if entry.GetUpgrade() != nil {
		if !slices.Contains(dataformat.SupportedContracts(), entry.GetUpgrade().Target) {
			return fmt.Errorf("unsupported upgrade contract %d", entry.GetUpgrade().Target)
		}
		if entry.Op != lobslawv1.LogOp_LOG_OP_PUT {
			return errors.New("upgrade requires PUT")
		}
		return nil
	}
	switch entry.Op {
	case lobslawv1.LogOp_LOG_OP_PUT:
		switch entry.Payload.(type) {
		case *lobslawv1.LogEntry_EmbedOutboxUpdate, *lobslawv1.LogEntry_ArchiveBatch, *lobslawv1.LogEntry_SessionAppend, *lobslawv1.LogEntry_ShareBatch, *lobslawv1.LogEntry_TaskAdmission, *lobslawv1.LogEntry_ProfileReviewUpdate:
			return nil
		}
	case lobslawv1.LogOp_LOG_OP_DELETE, lobslawv1.LogOp_LOG_OP_CLAIM:
	default:
		return fmt.Errorf("unknown log op: %v", entry.Op)
	}
	_, _, err := bucketAndPayload(entry)
	return err
}
