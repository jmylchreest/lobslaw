package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
)

// Override is one stored value that replaces the file value.
type Override struct {
	Value     int64
	UpdatedBy string
	UpdatedAt time.Time
}

// Snapshot is the effective tier 1 settings at one moment. It is immutable once published.
type Snapshot struct {
	caps            turn.BudgetCaps
	context         compute.ContextBudget
	maxRecall       int
	maxRecallTokens int
	revision        uint64
	overrides       map[string]Override
}

// Caps are the per-turn budget caps.
func (s *Snapshot) Caps() turn.BudgetCaps { return s.caps }

// ContextBudget bounds the history replayed into a turn.
func (s *Snapshot) ContextBudget() compute.ContextBudget { return s.context }

// RecallLimits are the passive recall bounds.
func (s *Snapshot) RecallLimits() (maxRecall, maxRecallTokens int) {
	return s.maxRecall, s.maxRecallTokens
}

// Revision is the stored record revision this snapshot was built from; zero means none.
func (s *Snapshot) Revision() uint64 { return s.revision }

// Overrides iterates the stored values in effect, in key order.
func (s *Snapshot) Overrides() iter.Seq2[string, Override] {
	return func(yield func(string, Override) bool) {
		for _, k := range slices.Sorted(maps.Keys(s.overrides)) {
			if !yield(k, s.overrides[k]) {
				return
			}
		}
	}
}

// Source reads the stored overrides.
type Source interface {
	Load() (memory.ClusterSettings, error)
}

// Live holds the effective snapshot and rebuilds it from the file values and the stored overrides.
type Live struct {
	file config.ComputeConfig
	base Snapshot
	src  Source
	log  *slog.Logger

	mu   sync.Mutex
	cur  atomic.Pointer[Snapshot]
	kick chan struct{}
}

// NewLive returns a Live whose first snapshot is the file values; call Reload to add stored overrides.
func NewLive(file config.ComputeConfig, src Source, log *slog.Logger) *Live {
	if log == nil {
		log = slog.Default()
	}
	l := &Live{file: file, src: src, log: log, kick: make(chan struct{}, 1)}
	l.base = Snapshot{
		caps:    compute.FromComputeConfig(file),
		context: compute.ContextBudgetFromConfig(file.Context),
	}
	l.base.maxRecall = int(positiveOr(file.MaxRecall, compute.DefaultMaxRecall))
	l.base.maxRecallTokens = int(positiveOr(file.MaxRecallTokens, compute.DefaultMaxRecallTokens))
	first := l.base
	l.cur.Store(&first)
	return l
}

// Current is the snapshot in effect; read it once as a turn starts.
func (l *Live) Current() *Snapshot { return l.cur.Load() }

// Caps is the current per-turn budget; it is a turn.BudgetSource.
func (l *Live) Caps() turn.BudgetCaps { return l.cur.Load().caps }

// ContextBudget is the current history budget.
func (l *Live) ContextBudget() compute.ContextBudget { return l.cur.Load().context }

// RecallLimits are the current passive recall bounds.
func (l *Live) RecallLimits() (maxRecall, maxRecallTokens int) { return l.cur.Load().RecallLimits() }

// Reload rebuilds the snapshot from the file and the stored overrides, stored winning; a read failure keeps the old one.
func (l *Live) Reload() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	var stored memory.ClusterSettings
	if l.src != nil {
		var err error
		if stored, err = l.src.Load(); err != nil {
			return err
		}
	}
	applied, ignored := Resolve(&l.file, stored)
	if len(ignored) > 0 {
		l.log.Warn("settings: ignoring stored values that are not valid live settings", "keys", ignored)
	}
	next := l.base
	next.revision = stored.Revision
	next.overrides = applied
	for key, o := range applied {
		entry, _ := Lookup(key)
		entry.apply(&next, o.Value)
	}
	l.cur.Store(&next)
	return nil
}

// OnSettingsChange is the FSM hook; it ignores every record except the cluster settings (and a restore, with no id).
func (l *Live) OnSettingsChange(id string) {
	if id == "" || id == memory.ClusterSettingsID() {
		select {
		case l.kick <- struct{}{}:
		default:
		}
	}
}

// Run reloads whenever the stored record changes, until ctx ends.
func (l *Live) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-l.kick:
			if err := l.Reload(); err != nil {
				l.log.Warn("settings: reload after a stored change failed; keeping the previous values", "err", err)
			}
		}
	}
}

// Resolve returns the stored values that are valid tier 1 overrides, and the keys it ignored.
func Resolve(file *config.ComputeConfig, stored memory.ClusterSettings) (applied map[string]Override, ignored []string) {
	applied = make(map[string]Override, len(stored.Values))
	for _, key := range slices.Sorted(maps.Keys(stored.Values)) {
		entry, ok := Lookup(key)
		var v int64
		if !ok || entry.Tier != Tier1 || json.Unmarshal(stored.Values[key].Value, &v) != nil || entry.Validate(v, file) != nil {
			ignored = append(ignored, key)
			continue
		}
		s := stored.Values[key]
		applied[key] = Override{Value: v, UpdatedBy: s.UpdatedBy, UpdatedAt: s.UpdatedAt}
	}
	return applied, ignored
}

// Difference is a stored override whose value is not the one config.toml gives.
type Difference struct {
	Key       string
	File      int64
	Stored    int64
	UpdatedBy string
	UpdatedAt time.Time
}

// Differences lists the valid stored overrides that differ from the file, in key order.
func Differences(file *config.ComputeConfig, stored memory.ClusterSettings) (diffs []Difference, ignored []string) {
	applied, ignored := Resolve(file, stored)
	for _, key := range slices.Sorted(maps.Keys(applied)) {
		entry, _ := Lookup(key)
		o := applied[key]
		if fv := entry.FileValue(file); fv != o.Value {
			diffs = append(diffs, Difference{Key: key, File: fv, Stored: o.Value, UpdatedBy: o.UpdatedBy, UpdatedAt: o.UpdatedAt})
		}
	}
	return diffs, ignored
}

// Describe is one line for a difference, for the doctor report.
func (d Difference) Describe() string {
	line := fmt.Sprintf("%s: file %d, stored %d", d.Key, d.File, d.Stored)
	if d.UpdatedBy != "" {
		line += " by " + d.UpdatedBy
	}
	if !d.UpdatedAt.IsZero() {
		line += " at " + d.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return line
}
