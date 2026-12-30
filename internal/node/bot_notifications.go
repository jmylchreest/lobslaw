package node

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"

	"github.com/jmylchreest/lobslaw/internal/notify"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

type botNotifier struct {
	n              *Node
	fallback       *notify.Service
	telegramEvents bool
}

// Validate checks the same live recipient ownership before preparation and delivery.
func (b botNotifier) Validate(ctx context.Context, message notify.Notification) error {
	_, err := b.recipientBot(ctx, message)
	return err
}

func (b botNotifier) recipientBot(ctx context.Context, message notify.Notification) (*pb.BotRecord, error) {
	if message.BotID == "" {
		return nil, nil
	}
	if b.n.botSvc == nil || b.n.inboxSvc == nil {
		return nil, errors.New("notify: bot delivery is unavailable")
	}
	bot, err := b.n.botSvc.Get(ctx, message.BotID)
	if err != nil {
		b.n.log.Warn("notify: bot lookup failed", "err", err)
		return nil, errors.New("notify: bot delivery is unavailable")
	}
	if b.n.identityResolver().Resolve(message.UserID).String() != bot.Owner {
		return nil, errors.New("notify: bot may only notify its owner")
	}
	return bot, nil
}

func (b botNotifier) Send(ctx context.Context, message notify.Notification) error {
	bot, err := b.recipientBot(ctx, message)
	if err != nil {
		return err
	}
	delivered := false
	if bot != nil {
		owner := bot.Owner
		if !message.ExpiresAt.IsZero() && message.ExpiresAt.Before(time.Now()) {
			return notify.ErrExpired
		}
		if message.ExpiresAt.IsZero() {
			message.ExpiresAt = time.Now().Add(notify.DefaultTTL)
		}
		_, err = b.n.inboxSvc.Journal(ctx, &pb.BotInboxItem{WorkRestrictions: turn.RestrictionsFrom(ctx), UntrustedExposure: turn.ExposureFrom(ctx), ConnectorProvenance: turn.ProvenanceFrom(ctx), Recipient: bot.Id, Sender: "notify:" + bot.Id + ":" + strconv.FormatInt(message.ExpiresAt.Unix(), 10), RequestedBy: owner, Kind: pb.InboxKind_INBOX_KIND_FYI, Subject: "Message from " + bot.DisplayName, Body: message.Body, Result: message.Body})
		if err != nil {
			return err
		}
		delivered = true
		if b.telegramEvents {
			message.SkipChannels = append(message.SkipChannels, "telegram")
		}
		message.UserID = strings.TrimPrefix(owner, "user:")
	}
	if b.fallback != nil {
		err := b.fallback.Send(ctx, message)
		if err != nil {
			if !delivered {
				return err
			}
			// Nowhere to send is not a failure: the journaled inbox item stands as the delivery.
			if errors.Is(err, notify.ErrUserUnbound) {
				return nil
			}
			// Any other failure risks the owner's bound channel missing it, so warn and surface the miss.
			warning := "notify: external routing failed; message kept in the inbox only"
			if errors.Is(err, notify.ErrUndelivered) {
				warning = "notify: external delivery failed; message kept in the inbox only"
			}
			if b.n.log != nil {
				b.n.log.Warn(warning, "err", err)
			}
			return fmt.Errorf("%w: %w", notify.ErrExternalUndelivered, err)
		}
		delivered = true
	}
	if !delivered {
		return notify.ErrUserUnbound
	}
	return nil
}
