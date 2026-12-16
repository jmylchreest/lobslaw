package readiness

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/github"
	"github.com/jmylchreest/lobslaw/internal/memory"
)

// Reader is the set of bounded GitHub reads Collect uses; *github.Service satisfies it.
type Reader interface {
	PullRequest(ctx context.Context, owner, repo string, number int) (github.PullRequest, error)
	PullRequestsFromBranch(ctx context.Context, owner, repo, state, branch string) (github.PullRequests, error)
	PullRequestReviews(ctx context.Context, owner, repo string, number int) (github.Page[github.Review], error)
	PullRequestComments(ctx context.Context, owner, repo string, number int) (github.Comments, error)
	PullRequestTimeline(ctx context.Context, owner, repo string, number int) (github.Timeline, error)
	CheckRuns(ctx context.Context, owner, repo, ref string) (github.CheckRuns, error)
	CombinedStatus(ctx context.Context, owner, repo, ref string) (github.CombinedStatus, error)
}

var _ Reader = (*github.Service)(nil)

const (
	prStateAll  = "all"
	stateOpen   = "open"
	stateClosed = "closed"
	// shaLength is the length of a full hex commit ID.
	shaLength = 40
)

// Collect gathers evidence pinned to key; failed or truncated reads become Gaps, a moved head or base marks it stale, and only a bad key or cancelled context errors.
func Collect(ctx context.Context, r Reader, key memory.ReviewKey) (Snapshot, error) {
	owner, repo, ok := strings.Cut(key.Repository, "/")
	if !ok || owner == "" || repo == "" || key.PRNumber == 0 || key.PRNumber > maxPRNumber {
		return Snapshot{}, errors.New("readiness: key needs an owner/repo and a pull request number")
	}
	c := collector{ctx: ctx, r: r, owner: owner, repo: repo, number: int(key.PRNumber), snap: Snapshot{Key: key}}
	c.run()
	return c.snap, ctx.Err()
}

// maxPRNumber keeps the conversion to int safe on every target.
const maxPRNumber = 1 << 31

type collector struct {
	ctx         context.Context
	r           Reader
	owner, repo string
	number      int
	snap        Snapshot
}

func (c *collector) gap(src Source, truncated bool) {
	c.snap.Gaps = append(c.snap.Gaps, Gap{Source: src, Truncated: truncated})
}

func (c *collector) run() {
	pr, err := c.r.PullRequest(c.ctx, c.owner, c.repo, c.number)
	if err != nil {
		c.gap(SourcePullRequest, false)
		return
	}
	c.snap.setPullRequest(pr)
	c.snap.Open = openState(pr.State)
	key := c.snap.Key
	if pr.Head.SHA != key.HeadSHA || pr.Base.SHA != key.BaseSHA {
		c.snap.Stale = true
		return
	}
	c.reviews()
	c.comments()
	c.timeline()
	c.checks()
	c.stack()
	c.recheck()
}

// openState is true only for an explicit open; a missing or unrecognised state is unknown.
func openState(state string) Tri {
	switch state {
	case stateOpen:
		return TriTrue
	case stateClosed:
		return TriFalse
	}
	return TriUnknown
}

func (s *Snapshot) setPullRequest(pr github.PullRequest) {
	s.HeadSHA, s.BaseSHA = pr.Head.SHA, pr.Base.SHA
	s.Author = pr.User.Login
	s.BaseRef, s.DefaultBranch = pr.Base.Ref, pr.Base.Repo.DefaultBranch
	switch {
	case pr.Draft == nil:
		s.Draft = TriUnknown
	case *pr.Draft:
		s.Draft = TriTrue
	default:
		s.Draft = TriFalse
	}
	for _, rr := range pr.RequestedReviewers {
		s.RequestedReviewers = append(s.RequestedReviewers, rr.Login)
	}
}

func (c *collector) reviews() {
	page, err := c.r.PullRequestReviews(c.ctx, c.owner, c.repo, c.number)
	if err != nil {
		c.gap(SourceReviews, false)
		return
	}
	c.snap.Reviews = page.Items
	if page.Truncated {
		c.gap(SourceReviews, true)
	}
}

func (c *collector) comments() {
	comments, err := c.r.PullRequestComments(c.ctx, c.owner, c.repo, c.number)
	if err != nil {
		c.gap(SourceComments, false)
		return
	}
	c.snap.Comments = slices.Concat(comments.Discussion, comments.Inline)
	if comments.Truncated {
		c.gap(SourceComments, true)
	}
}

func (c *collector) timeline() {
	tl, err := c.r.PullRequestTimeline(c.ctx, c.owner, c.repo, c.number)
	if err != nil {
		c.gap(SourceTimeline, false)
		return
	}
	c.snap.Timeline = tl.Events
	if tl.Truncated {
		c.gap(SourceTimeline, true)
	}
}

func (c *collector) checks() {
	head := c.snap.Key.HeadSHA
	runs, err := c.r.CheckRuns(c.ctx, c.owner, c.repo, head)
	if err != nil {
		c.gap(SourceChecks, false)
	} else {
		c.snap.CheckRuns = runs.CheckRuns
		if runs.Truncated {
			c.gap(SourceChecks, true)
		}
	}
	status, err := c.r.CombinedStatus(c.ctx, c.owner, c.repo, head)
	if err != nil {
		c.gap(SourceStatuses, false)
		return
	}
	if status.SHA != "" && status.SHA != head {
		c.gap(SourceStatuses, false)
		return
	}
	c.snap.Statuses = status.Statuses
	if status.Truncated {
		c.gap(SourceStatuses, true)
	}
}

// stack finds the pull request whose head is the pinned base commit on this pull request's base branch, in the same repository only.
func (c *collector) stack() {
	if !c.snap.stacked() {
		return
	}
	list, err := c.r.PullRequestsFromBranch(c.ctx, c.owner, c.repo, prStateAll, c.snap.BaseRef)
	if err != nil || list.Truncated {
		c.gap(SourceBase, err == nil)
		return
	}
	var matches []github.PullRequestSummary
	for _, p := range list.PullRequests {
		sameRepo := p.Head.Repo != nil && strings.EqualFold(p.Head.Repo.FullName, c.snap.Key.Repository)
		if sameRepo && p.Head.Ref == c.snap.BaseRef && c.pinnedBase(p.Head.SHA) {
			matches = append(matches, p)
		}
	}
	switch len(matches) {
	case 0:
		c.snap.Base = BaseState{}
	case 1:
		m := matches[0]
		c.snap.Base = BaseState{Found: true, Merged: m.MergedAt != "", Number: uint64(max(m.Number, 0)), HeadSHA: m.Head.SHA, BaseSHA: m.Base.SHA}
	default:
		c.gap(SourceBase, false)
	}
}

// pinnedBase reports whether sha is the full lowercase commit this pull request targets; anything else is not its base.
func (c *collector) pinnedBase(sha string) bool {
	base := c.snap.Key.BaseSHA
	if len(base) != shaLength || sha != base {
		return false
	}
	return !strings.ContainsFunc(base, func(r rune) bool { return (r < '0' || r > '9') && (r < 'a' || r > 'f') })
}

func (c *collector) recheck() {
	pr, err := c.r.PullRequest(c.ctx, c.owner, c.repo, c.number)
	if err != nil {
		c.gap(SourceRecheck, false)
		return
	}
	c.snap.RecheckOpen = openState(pr.State)
	if pr.Head.SHA != c.snap.Key.HeadSHA || pr.Base.SHA != c.snap.Key.BaseSHA {
		c.snap.Stale = true
	}
}
