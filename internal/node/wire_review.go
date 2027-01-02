package node

import (
	"context"
	"errors"
	"fmt"
	"iter"

	"github.com/jmylchreest/lobslaw/internal/bots"
	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/memory"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// reviewResponsibilities gives the console the review state store, and each responsibility's schedule, with errors in the console's vocabulary.
type reviewResponsibilities struct {
	store *memory.ReviewStateStore
	reviewScheduleStore
}

// reviewStoreOrNil is nil on a node that hosts no Raft state, so the routes answer unavailable.
func (n *Node) reviewStoreOrNil() gateway.ReviewStore {
	if n.raft == nil || n.store == nil {
		return nil
	}
	return reviewResponsibilities{store: memory.NewReviewStateStore(n.raft, n.store), reviewScheduleStore: n.reviewSchedules()}
}

// reviewSkillsOrNil resolves profile skills lazily, since the registry can be populated after the gateway is wired.
func (n *Node) reviewSkillsOrNil() gateway.ReviewSkills { return reviewSkills{n: n} }

type reviewSkills struct{ n *Node }

func (r reviewSkills) ProfileVersion(name string) (string, bool, error) {
	if r.n.skillRegistry == nil {
		return "", false, console.ErrUnavailable
	}
	// Refresh first: a just-imported version must pin now, not after the store watcher catches up.
	if r.n.skillStore != nil {
		if r.n.materialiser == nil {
			return "", false, console.ErrUnavailable
		}
		if err := r.n.loadStoredSkills(); err != nil {
			return "", false, fmt.Errorf("%w: refresh profile skills: %w", console.ErrUnavailable, err)
		}
	}
	skill, err := r.n.skillRegistry.Get(name)
	if err != nil {
		return "", false, nil
	}
	return skill.Manifest.Version, true, nil
}

// reviewStoreError separates a definite client error from a retryable outage and leaves faults untouched.
func reviewStoreError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, memory.ErrReviewNotFound):
		return fmt.Errorf("%w: review responsibility", bots.ErrNotFound)
	case errors.Is(err, memory.ErrReviewInvalid):
		return fmt.Errorf("%w: %w", console.ErrInvalid, err)
	case errors.Is(err, memory.ErrNoLeader), errors.Is(err, memory.ErrForwardUnavailable), memory.IsLeadershipChangeErr(err), errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%w: %w", console.ErrUnavailable, err)
	}
	return err
}

func (r reviewResponsibilities) SaveResponsibility(ctx context.Context, rec *lobslawv1.ReviewResponsibility) (*lobslawv1.ReviewResponsibility, error) {
	saved, err := r.store.SaveResponsibility(ctx, rec)
	return saved, reviewStoreError(err)
}

func (r reviewResponsibilities) GetResponsibility(ctx context.Context, owner, botID, id string) (*lobslawv1.ReviewResponsibility, error) {
	rec, err := r.store.GetResponsibility(ctx, owner, botID, id)
	return rec, reviewStoreError(err)
}

func (r reviewResponsibilities) ListResponsibilities(ctx context.Context, owner, botID string) iter.Seq2[*lobslawv1.ReviewResponsibility, error] {
	return func(yield func(*lobslawv1.ReviewResponsibility, error) bool) {
		for rec, err := range r.store.ListResponsibilities(ctx, owner, botID) {
			if !yield(rec, reviewStoreError(err)) {
				return
			}
		}
	}
}

func (r reviewResponsibilities) DeleteResponsibility(ctx context.Context, owner, botID, id string, revision uint64) error {
	return reviewStoreError(r.store.DeleteResponsibility(ctx, owner, botID, id, revision))
}

func (r reviewResponsibilities) Decisions(ctx context.Context, owner, botID, id string) iter.Seq2[*lobslawv1.ReviewDecision, error] {
	return func(yield func(*lobslawv1.ReviewDecision, error) bool) {
		for rec, err := range r.store.Decisions(ctx, owner, botID, id) {
			if !yield(rec, reviewStoreError(err)) {
				return
			}
		}
	}
}

func (r reviewResponsibilities) ModeHistory(ctx context.Context, owner, botID, id string) iter.Seq2[*lobslawv1.ReviewModeChange, error] {
	return func(yield func(*lobslawv1.ReviewModeChange, error) bool) {
		for rec, err := range r.store.ModeHistory(ctx, owner, botID, id) {
			if !yield(rec, reviewStoreError(err)) {
				return
			}
		}
	}
}
