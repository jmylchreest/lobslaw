package node

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/github/readiness"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
)

func (n *Node) postReviewReport(ctx context.Context, state *memory.ReviewStateStore, report readiness.ReviewReport) error {
	if n.hearth == nil || n.botSvc == nil {
		return errors.New("review report: Hearth unavailable")
	}
	r := report.Responsibility
	live, err := state.GetResponsibility(ctx, r.GetOwner(), r.GetBotId(), r.GetId())
	if err != nil {
		return fmt.Errorf("review report: responsibility unavailable: %w", err)
	}
	if !proto.Equal(live, r) {
		return errors.New("review report: responsibility changed")
	}
	bot, err := n.botSvc.Get(ctx, r.GetBotId())
	if err != nil || bot.GetOwner() != r.GetOwner() || !bot.GetEnabled() {
		return errors.New("review report: Hob ownership changed or unavailable")
	}
	title, markdown, err := readiness.RenderReviewReport(report)
	if err != nil {
		return err
	}
	const pageLimit = 12000
	page, err := readiness.RenderReviewReportPage(report, pageLimit)
	if err != nil {
		return err
	}
	ids := make([]string, len(report.Slices))
	localOnly := report.LocalOnly || turn.RestrictionsFrom(ctx).GetLocalOnly()
	for i, s := range report.Slices {
		ids[i] = s.Plan.SliceID
		localOnly = localOnly || s.Task == nil || s.Task.GetWorkRestrictions().GetLocalOnly()
	}
	id := memory.ReviewReportTurnID(r.Id, report.Slices[0].Plan.ReviewKey(), ids)
	_, err = n.hearth.PostDelivery(ctx, r.Owner, r.BotId, bot.GetGroupId(), id, "", title, page, "review.md", base64.StdEncoding.EncodeToString([]byte(markdown)), localOnly)
	return err
}
