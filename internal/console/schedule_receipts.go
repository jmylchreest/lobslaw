package console

import (
	"context"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

// ScheduleReceipt contains only the human-facing confirmation, not the
// scheduled prompt or the authority under which it will run.
type ScheduleReceipt struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	TurnID    string `json:"turn_id"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	Outcome   string `json:"outcome,omitempty"`
	CreatedAt string `json:"created_at"`
	DueAt     string `json:"due_at,omitempty"`
	NextRun   string `json:"next_run,omitempty"`
	Schedule  string `json:"schedule,omitempty"`
}

type receiptStore interface {
	ScheduleReceipts(ctx context.Context, owner, bot string) ([]ScheduleReceipt, error)
	CancelChatCommitment(ctx context.Context, owner, bot, id string) error
}

func (s *Service) scheduleReceiptOwner(ctx context.Context, claims *types.Claims, botID string) (string, receiptStore, error) {
	bot, err := s.ownedBot(ctx, claims, botID)
	if err != nil {
		return "", nil, err
	}
	if bot.Owner == "" || bot.Owner != Principal(claims.UserID) {
		return "", nil, ErrForbidden
	}
	store, ok := s.cfg.Routines.(receiptStore)
	if !ok {
		return "", nil, ErrUnavailable
	}
	return bot.Owner, store, nil
}

func (s *Service) ScheduleReceipts(ctx context.Context, claims *types.Claims, botID string) ([]ScheduleReceipt, error) {
	owner, store, err := s.scheduleReceiptOwner(ctx, claims, botID)
	if err != nil {
		return nil, err
	}
	return store.ScheduleReceipts(ctx, owner, botID)
}

func (s *Service) CancelChatCommitment(ctx context.Context, claims *types.Claims, botID, id string) error {
	owner, store, err := s.scheduleReceiptOwner(ctx, claims, botID)
	if err != nil {
		return err
	}
	if err := store.CancelChatCommitment(ctx, owner, botID, id); err != nil {
		return err
	}
	s.audit(claims, "commitment.cancel", id, botID)
	return nil
}
