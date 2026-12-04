package memory

import (
	"errors"
	"fmt"

	"google.golang.org/protobuf/proto"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func (f *FSM) checkBotWrite(id string, next *lobslawv1.BotRecord, groupLimit uint32) error {
	if next == nil {
		return nil
	}

	var prev lobslawv1.BotRecord
	raw, err := f.store.Get(BucketBots, id)
	switch {
	case err == nil:
		if err := proto.Unmarshal(raw, &prev); err != nil {
			return err
		}
	case !errors.Is(err, types.ErrNotFound):
		return err
	}
	if prev.GetDeleted() || prev.GetOwner() != "" && next.GetOwner() != prev.GetOwner() {
		return fmt.Errorf("%w: bot %q identity is reserved", ErrClaimConflict, id)
	}
	return f.checkBotGroupCapacity(&prev, next, groupLimit)
}

func (f *FSM) checkBotGroupCapacity(prev, next *lobslawv1.BotRecord, limit uint32) error {
	if limit == 0 || next.GetDeleted() || next.GetGroupId() == "" || next.GetOwner() == "" {
		return nil
	}
	// This bot already occupies a slot, even if the workshop is full.
	if prev.GetOwner() == next.GetOwner() && prev.GetGroupId() == next.GetGroupId() {
		return nil
	}
	count := uint32(0)
	if err := f.store.ForEach(BucketBots, func(_ string, raw []byte) error {
		var bot lobslawv1.BotRecord
		if err := proto.Unmarshal(raw, &bot); err != nil {
			return err
		}
		if !bot.Deleted && bot.Owner == next.Owner && bot.GroupId == next.GroupId {
			count++
		}
		return nil
	}); err != nil {
		return err
	}
	if count >= limit {
		return fmt.Errorf("%w: this workshop already has %d hobs", ErrClaimConflict, limit)
	}
	return nil
}

// Raft serializes this check with the write. A service-side count alone lets
// concurrent posts/retries both take the last slot. Active-to-active updates
// already occupy a slot, so completion retries and claim handoffs still work.
func (f *FSM) checkInboxCapacity(entry *lobslawv1.LogEntry) error {
	item := entry.GetBotInbox()
	if item == nil || entry.GetInboxMaxPending() == 0 || !outstandingInbox(item.GetStatus()) {
		return nil
	}
	raw, err := f.store.Get(BucketBotInbox, entry.GetId())
	if err == nil {
		var prev lobslawv1.BotInboxItem
		if err := proto.Unmarshal(raw, &prev); err != nil {
			return err
		}
		if outstandingInbox(prev.GetStatus()) {
			return nil
		}
	} else if !errors.Is(err, types.ErrNotFound) {
		return err
	}
	svc := NewInboxService(nil, f.store, int(entry.GetInboxMaxPending()))
	n, err := svc.countPending(item.GetRecipient())
	if err != nil {
		return err
	}
	if n >= svc.maxPending {
		return ErrInboxFull
	}
	return nil
}

func outstandingInbox(status lobslawv1.InboxStatus) bool {
	return status == lobslawv1.InboxStatus_INBOX_STATUS_PENDING || status == lobslawv1.InboxStatus_INBOX_STATUS_CLAIMED || status == lobslawv1.InboxStatus_INBOX_STATUS_WAITING
}
