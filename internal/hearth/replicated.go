package hearth

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// ErrWorkspaceFull means the store rejected the size before attempting a write.
var ErrWorkspaceFull = errors.New("hearth: workspace storage is full")

type WorkspaceRecord struct {
	Revision uint64
	Data     []byte
	// Save-only headroom for compact completion records, including the end
	// timestamp, task reference and a short diagnostic for each active job.
	ReserveBytes int
}

// WorkspaceStore commits an owner's complete durable state by revision.
// The live gateway is a single writer; the preview keeps isolated local data.
type WorkspaceStore interface {
	Load(context.Context) (map[string]WorkspaceRecord, error)
	Save(context.Context, string, WorkspaceRecord) error
}

func OpenReplicated(dir string, opts Options, store WorkspaceStore) (*Service, error) {
	s := &Service{opts: opts, replica: store}
	if _, err := os.Stat(filepath.Join(dir, "workspace.enc")); err == nil {
		if _, err := os.Stat(filepath.Join(dir, "workspace.key")); err != nil {
			return nil, err
		}
		old, err := openLocal(dir, opts)
		if err != nil {
			return nil, err
		}
		s.legacy = old.state
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return s, nil
}

// Initialize after Raft can serve writes. Do not expose or execute legacy jobs
// until migration has committed. Existing replicated state always wins.
func (s *Service) ready(ctx context.Context) error {
	if s.replica == nil {
		return nil
	}
	if s.loaded.Load() {
		return nil
	}
	s.initMu.Lock()
	defer s.initMu.Unlock()
	if s.loaded.Load() {
		return nil
	}
	s.mu.Lock()
	err := s.loadReplicated(ctx)
	if err == nil {
		for owner, w := range s.legacy {
			if s.state[owner] == nil {
				if err = s.saveReplicated(owner, w); err != nil {
					break
				}
			}
		}
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if err := s.pauseDisabledMonitors(); err != nil {
		return err
	}
	s.legacy = nil
	s.loaded.Store(true)
	return nil
}

func (s *Service) loadReplicated(ctx context.Context) error {
	records, err := s.replica.Load(ctx)
	if err != nil {
		return err
	}
	if s.state == nil {
		s.state = make(map[string]*workspace, len(records))
		s.revision = make(map[string]uint64, len(records))
	}
	for owner, record := range records {
		if record.Revision <= s.revision[owner] {
			continue // this replica may still be catching up to an acknowledged write
		}
		w := newWorkspace()
		if err := json.Unmarshal(record.Data, w); err != nil {
			return err
		}
		numberJobs(w)
		s.state[owner], s.revision[owner] = w, record.Revision
	}
	return nil
}

// Caller holds mu. Commit before exposing the value or dispatching a side effect.
func (s *Service) saveReplicated(owner string, w *workspace) error {
	data, err := json.Marshal(w)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rev := s.revision[owner]
	record := WorkspaceRecord{Revision: rev, Data: data}
	for _, j := range w.Jobs {
		if !terminal(j.State) {
			record.ReserveBytes += 512
		}
	}
	if err := s.replica.Save(ctx, owner, record); err != nil {
		if errors.Is(err, ErrWorkspaceFull) {
			return err
		}
		// A failed acknowledgement may still have committed. Refresh the
		// authoritative revision before the next edit retries.
		refresh, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		_ = s.loadReplicated(refresh)
		return err
	}
	s.state[owner], s.revision[owner] = w, rev+1
	return nil
}
