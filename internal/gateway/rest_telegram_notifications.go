package gateway

import (
	"context"
	"errors"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jmylchreest/lobslaw/internal/notify"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func (s *Server) validateNotificationBot(ctx context.Context, owner, botID string) error {
	user, ok := s.enrolledUser(ctx, strings.TrimPrefix(owner, "user:"))
	if !ok {
		return errors.New("notification owner is no longer enrolled")
	}
	if s.cfg.RemoteConsole != nil {
		_, err := s.cfg.RemoteConsole.QueryConsole(ctx, &pb.QueryConsoleRequest{Identity: consoleIdentity(&types.Claims{UserID: user.ID, Roles: user.Roles, Scope: s.cfg.DefaultScope}), Query: &pb.QueryConsoleRequest_Bot{Bot: &pb.ConsoleTarget{Id: botID}}})
		return err
	}
	if s.cfg.Bots == nil {
		return errors.New("bot registry unavailable")
	}
	bot, err := s.cfg.Bots.Get(ctx, botID)
	if err != nil || bot.Owner != owner {
		return errors.New("notification agent is unavailable or no longer belongs to this owner")
	}
	return nil
}

// A complete empty page can retire receipts for events no longer active; cleanup applies age/count thresholds.
func (s *Server) telegramNotificationPage(ctx context.Context, owner, cursor string) (notify.EventPage, error) {
	if s.cfg.Hearth != nil && s.cfg.Hearth.Quiet(owner, time.Now()) {
		return notify.EventPage{Incomplete: true}, nil
	}
	page, err := s.notificationEventPage(ctx, owner, cursor)
	if err != nil || s.cfg.Telegram == nil || !s.cfg.Telegram.TaskDecisionsEnabled() {
		return page, err
	}
	// Approval records own decision notices, including while the inbox lags a decision.
	kept := page.Events[:0]
	for _, event := range page.Events {
		if event.TaskID != "" && strings.Contains(event.ID, ":attention:") {
			current, err := s.cfg.Telegram.cfg.TaskApprovals.GetTaskApproval(ctx, &pb.GetTaskApprovalRequest{Owner: owner, Id: event.TaskID})
			if err != nil {
				s.log.Warn("telegram: attention task lookup failed", "err", err)
				if status.Code(err) != codes.NotFound && status.Code(err) != codes.PermissionDenied {
					page.Incomplete = true
					continue
				}
			}
			// Waiting tasks get their own decision message; a task needing recovery has none, so it still alerts here.
			if err == nil && current.GetRecord().GetState() != pb.TaskApprovalState_TASK_APPROVAL_STATE_OUTCOME_UNKNOWN || status.Code(err) == codes.PermissionDenied {
				continue
			}
		}
		kept = append(kept, event)
	}
	page.Events = kept
	return page, nil
}

func (s *Server) runTelegramNotifications(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		leg, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := s.cfg.Telegram.DispatchNotificationPages(leg, s.telegramNotificationPage)
		cancel()
		if err != nil && ctx.Err() == nil {
			s.log.Warn("telegram: task notification delivery deferred", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.cfg.Telegram.taskDecisionWake:
		}
	}
}
