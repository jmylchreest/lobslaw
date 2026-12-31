package node

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/promptguard"
	"github.com/jmylchreest/lobslaw/internal/skills"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type learnedReviews struct{ n *Node }

func (n *Node) learnedReviews() gateway.LearnedReviews {
	if n.selfTaught == nil || n.policyEngine == nil {
		return nil
	}
	return learnedReviews{n: n}
}

func (r learnedReviews) authorise(ctx context.Context, claims *types.Claims) (string, error) {
	if claims == nil || claims.UserID == "" || !commandAuthorizer(r).AllowsCommand(ctx, claims, "learned") {
		return "", gateway.ErrLearnedReviewForbidden
	}
	return r.n.identityResolver().Resolve(claims.UserID).String(), nil
}

func (r learnedReviews) owns(ctx context.Context, human, author string) bool {
	if human == "" || author == "" {
		return false
	}
	if human == author {
		return true
	}
	if !strings.HasPrefix(author, "bot:") || r.n.botSvc == nil {
		return false
	}
	bot, err := r.n.botSvc.Get(ctx, strings.TrimPrefix(author, "bot:"))
	return err == nil && !bot.Deleted && bot.Owner == human
}

func (r learnedReviews) List(ctx context.Context, claims *types.Claims) ([]gateway.LearnedReview, error) {
	owner, err := r.authorise(ctx, claims)
	if err != nil {
		return nil, err
	}
	rows, err := r.n.selfTaught.List(memory.SelfTaughtQuery{})
	if err != nil {
		return nil, err
	}
	var out []gateway.LearnedReview
	for _, rec := range rows {
		if r.owns(ctx, owner, rec.Owner) && (rec.State == lobslawv1.SelfTaughtState_SELF_TAUGHT_STATE_PROPOSED || rec.Pending != nil) {
			out = append(out, learnedReviewView(rec))
		}
	}
	return out, nil
}

func (r learnedReviews) Get(ctx context.Context, claims *types.Claims, id string) (gateway.LearnedReview, error) {
	owner, err := r.authorise(ctx, claims)
	if err != nil {
		return gateway.LearnedReview{}, err
	}
	rec, err := r.n.selfTaught.Get(id)
	if err != nil || !r.owns(ctx, owner, rec.Owner) {
		return gateway.LearnedReview{}, gateway.ErrLearnedReviewNotFound
	}
	if rec.State != lobslawv1.SelfTaughtState_SELF_TAUGHT_STATE_PROPOSED && rec.Pending == nil {
		return gateway.LearnedReview{}, gateway.ErrLearnedReviewConflict
	}
	review := learnedReviewView(rec)
	review.Warnings = learnedWarnings(memory.SelfTaughtReviewFindings(rec))
	return review, nil
}

func (r learnedReviews) Decide(ctx context.Context, claims *types.Claims, id string, revision uint64, digest string, approve bool) (string, error) {
	owner, err := r.authorise(ctx, claims)
	if err != nil {
		return "", err
	}
	proposal, err := r.n.selfTaught.Get(id)
	if err != nil || !r.owns(ctx, owner, proposal.GetOwner()) {
		return "", gateway.ErrLearnedReviewNotFound
	}
	rec, err := r.n.selfTaught.DecideReviewed(ctx, id, revision, digest, proposal.Owner, approve)
	if errors.Is(err, memory.ErrClaimConflict) || errors.Is(err, memory.ErrNotProposed) {
		return "", gateway.ErrLearnedReviewConflict
	}
	if err != nil {
		return "", err
	}
	if !approve {
		if rec.State == lobslawv1.SelfTaughtState_SELF_TAUGHT_STATE_ARCHIVED {
			return "Proposal denied and archived. It will not be activated.", nil
		}
		return "Amendment denied. The existing approved version is unchanged.", nil
	}
	if rec.Kind != lobslawv1.SelfTaughtKind_SELF_TAUGHT_KIND_SKILL {
		return "Approval recorded. The learned instruction is active.", nil
	}
	if r.n.materialiser == nil || r.n.skillRegistry == nil {
		return "Approval recorded. Skill activation is pending on a compute node; this node has no skill materialiser.", nil
	}
	if err := r.n.materialiseOnce(); err != nil {
		return "Approval recorded, but local skill activation failed: " + err.Error(), nil
	}
	installed, err := r.n.skillRegistry.Get(rec.Name)
	if err != nil || !reviewedSkillInstalled(installed, rec) {
		return "Approval recorded, but this skill is not active on this node. Materialisation failed or a higher-trust skill owns the name; an operator should check the skill registry and logs.", nil
	}
	return "Approval recorded. The reviewed skill is installed and active on this node.", nil
}

func learnedReviewView(rec *lobslawv1.SelfTaughtRecord) gateway.LearnedReview {
	out := gateway.LearnedReview{ID: rec.Id, Author: rec.Owner, Name: rec.Name, Description: rec.Description, Body: rec.Body, Files: rec.Files, Revision: rec.Revision, Digest: memory.SelfTaughtReviewDigest(rec), TurnID: rec.TurnId, Active: rec.State == lobslawv1.SelfTaughtState_SELF_TAUGHT_STATE_ACTIVE,
		OutsideContent: memory.SelfTaughtReviewOutsideContent(rec), Origin: learnedOrigin(rec)}
	if p := rec.Pending; p != nil {
		out.Pending = &gateway.LearnedChange{Description: p.Description, Body: p.Body, Files: p.Files, Rationale: p.Rationale, TurnID: p.TurnId}
	}
	return out
}

func learnedOrigin(rec *lobslawv1.SelfTaughtRecord) string {
	switch {
	case rec.Pending != nil:
		return "unknown" // the record says who wrote it, not who amended it
	case rec.Origin == lobslawv1.SelfTaughtOrigin_SELF_TAUGHT_ORIGIN_REVIEW_FORK:
		return "review"
	case rec.Origin == lobslawv1.SelfTaughtOrigin_SELF_TAUGHT_ORIGIN_USER_DIRECTED:
		return "job"
	default:
		return "unknown"
	}
}

// learnedWarnings gives one sentence per kind of finding, never the matched text.
func learnedWarnings(findings []promptguard.Finding) []string {
	var warnings []string
	for _, finding := range findings {
		if warning := learnedWarning(finding.Detector); !slices.Contains(warnings, warning) {
			warnings = append(warnings, warning)
		}
	}
	return warnings
}

func learnedWarning(detector promptguard.Detector) string {
	switch detector {
	case promptguard.DetectorInvisible:
		return "Some characters are hidden or change the order the text is shown in."
	case promptguard.DetectorDelimiter:
		return "Some text looks like markers the system uses internally."
	case promptguard.DetectorInstruction:
		return "Some wording tries to override other instructions."
	case promptguard.DetectorExfil:
		return "A web address appears in the same text as a password, key or secret file."
	default:
		return "The server's checks found something unusual in the text."
	}
}

func reviewedSkillInstalled(skill *skills.Skill, rec *lobslawv1.SelfTaughtRecord) bool {
	if skill == nil || skill.Tier != skills.TierAgent || skill.BodySHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(rec.Body))) {
		return false
	}
	for name, body := range rec.Files {
		if !filepath.IsLocal(name) {
			return false
		}
		raw, err := os.ReadFile(filepath.Join(skill.ManifestDir, name))
		if err != nil || string(raw) != body {
			return false
		}
	}
	// Materialised skills also carry the body in the reference index.
	return len(skill.Manifest.References) == len(rec.Files)+1
}
