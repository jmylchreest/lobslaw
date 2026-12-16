package console

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// MaxReviewDecisionsListed mirrors the store's per-responsibility retention, which console cannot import.
const MaxReviewDecisionsListed = 200

// ReviewDecisionView is the wire shape of one retained shadow decision; the class is its eligible flag and holds.
type ReviewDecisionView struct {
	Repository             string   `json:"repository"`
	PR                     uint64   `json:"pr"`
	HeadSHA                string   `json:"head_sha"`
	BaseSHA                string   `json:"base_sha"`
	Eligible               bool     `json:"eligible"`
	Holds                  []string `json:"holds"`
	Releases               []string `json:"releases"`
	Unknown                []string `json:"unknown"`
	EvaluatedAt            string   `json:"evaluated_at"`
	ResponsibilityRevision uint64   `json:"responsibility_revision"`
	ProfileSkill           string   `json:"profile_skill"`
	ProfileVersion         string   `json:"profile_version"`
	Mode                   string   `json:"mode"`
}

// ReviewDecisionViewOf renders a stored decision.
func ReviewDecisionViewOf(d *pb.ReviewDecision) ReviewDecisionView {
	v := ReviewDecisionView{
		Repository: d.GetRepository(), PR: d.GetPrNumber(), HeadSHA: d.GetHeadSha(), BaseSHA: d.GetBaseSha(),
		Eligible: d.GetEligible(), Holds: nonNil(d.GetHolds()), Releases: nonNil(d.GetReleases()), Unknown: nonNil(d.GetUnknown()),
		ResponsibilityRevision: d.GetResponsibilityRevision(), ProfileSkill: d.GetProfileSkill(), ProfileVersion: d.GetProfileVersion(),
		Mode: enumName(d.GetMode().String(), reviewModePrefix),
	}
	if ts := d.GetEvaluatedAt(); ts != nil {
		v.EvaluatedAt = ts.AsTime().UTC().Format(time.RFC3339Nano)
	}
	return v
}

// ReviewDecisions lists the retained decisions of one responsibility on an owned bot, newest first in a fixed order.
func (s *Service) ReviewDecisions(ctx context.Context, claims *types.Claims, botID, id string) ([]ReviewDecisionView, error) {
	rec, owner, err := s.reviewRecord(ctx, claims, botID, id)
	if err != nil {
		return nil, err
	}
	var rows []*pb.ReviewDecision
	for d, err := range s.cfg.Reviews.Decisions(ctx, owner, botID, rec.Id) {
		if err != nil {
			return nil, err
		}
		if len(rows) == MaxReviewDecisionsListed {
			return nil, fmt.Errorf("review decision log holds more than %d entries", MaxReviewDecisionsListed)
		}
		rows = append(rows, d)
	}
	slices.SortStableFunc(rows, compareReviewDecisions)
	out := make([]ReviewDecisionView, len(rows))
	for i, d := range rows {
		out[i] = ReviewDecisionViewOf(d)
	}
	return out, nil
}

// compareReviewDecisions orders newest first, then by repository, PR and head so equal times never reorder.
func compareReviewDecisions(a, b *pb.ReviewDecision) int {
	return cmp.Or(
		b.GetEvaluatedAt().AsTime().Compare(a.GetEvaluatedAt().AsTime()),
		strings.Compare(a.GetRepository(), b.GetRepository()),
		cmp.Compare(a.GetPrNumber(), b.GetPrNumber()),
		strings.Compare(a.GetHeadSha(), b.GetHeadSha()),
		strings.Compare(a.GetBaseSha(), b.GetBaseSha()),
	)
}
