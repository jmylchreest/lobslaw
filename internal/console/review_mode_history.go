package console

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// MaxReviewModeHistoryListed mirrors the store's per-responsibility retention, which console cannot import.
const MaxReviewModeHistoryListed = 64

// ReviewModeHistoryView is the wire shape of one recorded mode change.
type ReviewModeHistoryView struct {
	Sequence uint64 `json:"sequence"`
	From     string `json:"from"`
	To       string `json:"to"`
	Actor    string `json:"actor"`
	At       string `json:"at"`
	Reason   string `json:"reason,omitempty"`
	Revision uint64 `json:"revision"`
}

// ReviewModeHistoryViewOf renders a stored mode change.
func ReviewModeHistoryViewOf(c *pb.ReviewModeChange) ReviewModeHistoryView {
	v := ReviewModeHistoryView{
		Sequence: c.GetSequence(), From: enumName(c.GetFrom().String(), reviewModePrefix), To: enumName(c.GetTo().String(), reviewModePrefix),
		Actor: c.GetActor(), Reason: c.GetReason(), Revision: c.GetRevision(),
	}
	if ts := c.GetAt(); ts != nil {
		v.At = ts.AsTime().UTC().Format(time.RFC3339Nano)
	}
	return v
}

// ReviewModeHistory lists the recorded mode changes of one responsibility on an owned bot, newest first.
func (s *Service) ReviewModeHistory(ctx context.Context, claims *types.Claims, botID, id string) ([]ReviewModeHistoryView, error) {
	rec, owner, err := s.reviewRecord(ctx, claims, botID, id)
	if err != nil {
		return nil, err
	}
	var rows []*pb.ReviewModeChange
	for c, err := range s.cfg.Reviews.ModeHistory(ctx, owner, botID, rec.Id) {
		if err != nil {
			return nil, err
		}
		if len(rows) == MaxReviewModeHistoryListed {
			return nil, fmt.Errorf("review mode history holds more than %d entries", MaxReviewModeHistoryListed)
		}
		rows = append(rows, c)
	}
	slices.SortStableFunc(rows, func(a, b *pb.ReviewModeChange) int { return cmp.Compare(b.GetSequence(), a.GetSequence()) })
	out := make([]ReviewModeHistoryView, len(rows))
	for i, c := range rows {
		out[i] = ReviewModeHistoryViewOf(c)
	}
	return out, nil
}
