package console

import (
	"context"
	"fmt"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/bots"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// DeleteImpact is what deleting a Hob would cancel and what it would leave running.
type DeleteImpact struct {
	QueuedJobs int `json:"queued_jobs"`
	Schedules  int `json:"schedules"`
	// HeldJobs are claimed or task-linked items that are left to finish and stay recorded.
	HeldJobs int `json:"held_jobs"`
}

// botScheduleControl counts and cancels the scheduled work a bot owns; the Routines adapter provides it.
type botScheduleControl interface {
	CountBotSchedules(ctx context.Context, bot string) (int, error)
	CancelBotSchedules(ctx context.Context, bot string) (int, error)
}

// BotDeleteImpact reports, for the owner only, what deleting the Hob would cancel.
func (s *Service) BotDeleteImpact(ctx context.Context, claims *types.Claims, id string) (DeleteImpact, error) {
	if _, err := s.ownedBot(ctx, claims, id); err != nil {
		return DeleteImpact{}, err
	}
	queued, held, err := s.classifyInbox(ctx, id)
	if err != nil {
		return DeleteImpact{}, err
	}
	impact := DeleteImpact{QueuedJobs: len(queued), HeldJobs: held}
	if impact.Schedules, err = s.countSchedules(ctx, id); err != nil {
		return DeleteImpact{}, err
	}
	return impact, nil
}

// leadsTeam names a team the bot still coordinates, or "".
func (s *Service) leadsTeam(ctx context.Context, id string) (string, error) {
	if s.cfg.Groups == nil {
		return "", nil
	}
	groups, err := s.cfg.Groups.List(ctx)
	if err != nil {
		return "", err
	}
	for _, g := range groups {
		if strings.TrimSpace(g.GetCoordinatorBotId()) == id {
			return firstNonEmpty(g.GetName(), g.GetId()), nil
		}
	}
	return "", nil
}

// classifyInbox splits a bot's unfinished items into those a delete can cancel and a count of those it must leave.
func (s *Service) classifyInbox(ctx context.Context, id string) ([]*lobslawv1.BotInboxItem, int, error) {
	if s.cfg.Inbox == nil {
		return nil, 0, nil
	}
	items, err := s.cfg.Inbox.List(ctx, id, bots.InboxFilter{Statuses: []lobslawv1.InboxStatus{
		lobslawv1.InboxStatus_INBOX_STATUS_PENDING, lobslawv1.InboxStatus_INBOX_STATUS_CLAIMED, lobslawv1.InboxStatus_INBOX_STATUS_WAITING,
	}})
	if err != nil {
		return nil, 0, err
	}
	now := s.now()
	var cancellable []*lobslawv1.BotInboxItem
	held := 0
	for _, item := range items {
		liveClaim := item.GetStatus() == lobslawv1.InboxStatus_INBOX_STATUS_CLAIMED && (item.GetClaimExpiresAt() == nil || !item.GetClaimExpiresAt().AsTime().Before(now))
		if item.GetTaskId() != "" || liveClaim {
			held++
			continue
		}
		cancellable = append(cancellable, item)
	}
	return cancellable, held, nil
}

func (s *Service) scheduleControl() (botScheduleControl, error) {
	if s.cfg.Routines == nil {
		return nil, nil
	}
	control, ok := s.cfg.Routines.(botScheduleControl)
	if !ok {
		return nil, ErrUnavailable
	}
	return control, nil
}

func (s *Service) countSchedules(ctx context.Context, id string) (int, error) {
	control, err := s.scheduleControl()
	if control == nil {
		return 0, err
	}
	return control.CountBotSchedules(ctx, id)
}

// retireBotWork cancels what a deleted bot left queued or scheduled and returns what it cancelled and held.
func (s *Service) retireBotWork(ctx context.Context, id string) (DeleteImpact, error) {
	var done DeleteImpact
	queued, held, err := s.classifyInbox(ctx, id)
	if err != nil {
		return done, fmt.Errorf("list queued jobs: %w", err)
	}
	done.HeldJobs = held
	for _, item := range queued {
		if _, err := s.cfg.Inbox.Cancel(ctx, id, item.GetId()); err != nil {
			s.log.Warn("console: queued job left after delete", "bot", id, "item", item.GetId(), "err", err)
			done.HeldJobs++
			continue
		}
		done.QueuedJobs++
	}
	control, err := s.scheduleControl()
	if control == nil {
		return done, err
	}
	if done.Schedules, err = control.CancelBotSchedules(ctx, id); err != nil {
		return done, fmt.Errorf("cancel schedules: %w", err)
	}
	return done, nil
}
