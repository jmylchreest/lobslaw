package readiness

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jmylchreest/lobslaw/internal/github"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// Discovery names and bounds; the schedule parameter keys are shared with the console writer.
const (
	// DiscoveryHandlerRef names the scheduler handler that discovers pull requests for one responsibility.
	DiscoveryHandlerRef = "github:review-discovery"
	// MaxDiscoveredPRsPerRun bounds the pull requests one firing hands to the dispatcher.
	MaxDiscoveredPRsPerRun = 8
	// DiscoveryRunTimeout keeps a firing inside the scheduler's claim lease.
	DiscoveryRunTimeout = 4 * time.Minute

	ParamRequestedBy    = "requested_by"
	ParamResponsibility = "responsibility"
	ParamRules          = "rules"
	// ParamCursor is the last pull request key a firing finished, so the next one resumes after it.
	ParamCursor = "review_cursor"

	discoveryScheduleIDPrefix = "review-discovery-"
	discoveryPRState          = "open"
	cursorSeparator           = "#"
	// discoverySliceShare is how many slices one pull request may take per pass, so the shared budget spreads across the pull requests owed slices.
	discoverySliceShare = 1
)

// DiscoveryScheduleID is the one scheduled task a responsibility owns; it is derived so create, update and delete need no lookup.
func DiscoveryScheduleID(responsibilityID string) string {
	return discoveryScheduleIDPrefix + responsibilityID
}

// Lister lists one repository's pull requests through the owner's GitHub App connection.
type Lister interface {
	PullRequests(ctx context.Context, owner, repo, state string) (github.PullRequests, error)
}

var _ Lister = (*github.Service)(nil)

// PRDispatcher is the single-pull-request path that discovery hands every candidate to.
type PRDispatcher interface {
	Run(context.Context, DispatchInput) (DispatchResult, error)
}

var _ PRDispatcher = Dispatcher{}

// Discovery lists a responsibility's open pull requests, read-only, and dispatches a bounded, fairly rotating window of them.
type Discovery struct {
	Lister     Lister
	Dispatcher PRDispatcher
	Active     func() bool
}

// DiscoveryInput comes from a live owner-configured responsibility, never from repository text.
type DiscoveryInput struct {
	Responsibility *pb.ReviewResponsibility
	ReviewerLogin  string
	RulesPaths     []string
	Claims         *pb.Claims
	// Cursor is the key the previous firing finished; empty starts from the first pull request.
	Cursor string
}

// DiscoveryResult reports one firing; Cursor is always safe to persist, even when the firing failed.
type DiscoveryResult struct {
	Cursor string
	// Candidates counts the pull requests that passed the author filter in complete listings.
	Candidates int
	Visited    int
	Queued     []string
	// Incomplete names the repositories whose listing failed or was truncated; none of their pull requests was considered.
	Incomplete []string
}

// Summary is the one-line outcome stored on the schedule, naming every incomplete repository.
func (r DiscoveryResult) Summary() string {
	out := fmt.Sprintf("visited %d of %d pull requests, queued %d", r.Visited, r.Candidates, len(r.Queued))
	if len(r.Incomplete) > 0 {
		out += "; incomplete listing, nothing considered from: " + strings.Join(r.Incomplete, ", ")
	}
	return out
}

type candidate struct {
	repo   string
	number uint64
}

func (c candidate) key() string { return c.repo + cursorSeparator + strconv.FormatUint(c.number, 10) }

func compareCandidates(a, b candidate) int {
	return cmp.Or(cmp.Compare(a.repo, b.repo), cmp.Compare(a.number, b.number))
}

// parseCursor reads a key written by this package; anything else restarts the rotation.
func parseCursor(s string) (candidate, bool) {
	repo, num, ok := strings.Cut(s, cursorSeparator)
	n, err := strconv.ParseUint(num, 10, 32)
	return candidate{repo, n}, ok && err == nil && repo != ""
}

// Run takes a firing's window, in repository then number order after the cursor, and hands each pull request to the dispatcher.
func (d Discovery) Run(ctx context.Context, in DiscoveryInput) (DiscoveryResult, error) {
	out := DiscoveryResult{Cursor: in.Cursor}
	r := in.Responsibility
	switch {
	case d.Active == nil || !d.Active():
		return out, errors.New("review discovery: data contract 13 is not active")
	case d.Lister == nil || d.Dispatcher == nil:
		return out, errors.New("review discovery: dependencies unavailable")
	case r == nil || r.Mode != pb.ReviewMode_REVIEW_MODE_SHADOW:
		return out, errors.New("review discovery: only shadow responsibilities are supported")
	case len(r.Repositories) == 0 || len(in.RulesPaths) == 0:
		return out, errors.New("review discovery: repositories and pinned profile rules are required")
	}
	policy, err := PolicyOf(r, in.ReviewerLogin)
	if err != nil {
		return out, err
	}
	var failures []error
	var all []candidate
	for _, repo := range slices.Sorted(slices.Values(r.Repositories)) {
		found, err := d.list(ctx, repo, policy)
		if err != nil {
			out.Incomplete = append(out.Incomplete, repo)
			failures = append(failures, err)
			continue
		}
		all = append(all, found...)
	}
	slices.SortFunc(all, compareCandidates)
	all = slices.CompactFunc(all, func(a, b candidate) bool { return a == b })
	out.Candidates = len(all)
	window := rotate(all, in.Cursor)
	window = window[:min(len(window), MaxDiscoveredPRsPerRun)]
	budget := MaxDispatchPerRun
	run := func(c candidate, share int) DispatchResult {
		res, err := d.Dispatcher.Run(ctx, DispatchInput{Responsibility: r, Repository: c.repo, PR: c.number, ReviewerLogin: in.ReviewerLogin, RulesPaths: in.RulesPaths, Claims: in.Claims, SliceBudget: &share})
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", c.key(), err))
		}
		out.Queued = append(out.Queued, res.Queued...)
		budget -= len(res.Queued)
		return res
	}
	// DECISION: every window entry is visited even with no budget left, so one large pull request cannot hide the others from observation and harvest.
	visited, starved := 0, -1
	var owed []candidate
	for i, c := range window {
		if ctx.Err() != nil {
			failures = append(failures, ctx.Err())
			break
		}
		share := min(budget, discoverySliceShare)
		res := run(c, share)
		visited++
		out.Visited++
		switch {
		case res.Deferred == 0:
		case share == 0:
			if starved < 0 {
				starved = i
			}
		case len(res.Queued) > 0:
			owed = append(owed, c)
		}
	}
	// Budget left after the fair first pass goes round-robin to the pull requests that still want slices.
	for budget > 0 && len(owed) > 0 && ctx.Err() == nil {
		var still []candidate
		for _, c := range owed {
			if budget == 0 {
				break
			}
			if res := run(c, min(budget, discoverySliceShare)); res.Deferred > 0 && len(res.Queued) > 0 {
				still = append(still, c)
			}
		}
		owed = still
	}
	// The cursor stops before the first pull request that was owed slices but got none, so the next firing serves it first.
	switch {
	case starved > 0:
		out.Cursor = window[starved-1].key()
	case starved < 0 && visited > 0:
		out.Cursor = window[visited-1].key()
	}
	return out, errors.Join(failures...)
}

// list returns a repository's admitted open pull requests, or an error when the listing cannot be trusted as complete.
func (d Discovery) list(ctx context.Context, repo string, policy Policy) ([]candidate, error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok {
		return nil, fmt.Errorf("%s: repository must be owner/name", repo)
	}
	listed, err := d.Lister.PullRequests(ctx, owner, name, discoveryPRState)
	if err != nil {
		return nil, fmt.Errorf("%s: list pull requests: %w", repo, err)
	}
	if listed.Truncated {
		return nil, fmt.Errorf("%s: more than %d open pull requests, so the listing is incomplete", repo, github.MaxPullRequests)
	}
	found := make([]candidate, 0, len(listed.PullRequests))
	for _, pr := range listed.PullRequests {
		if pr.Number <= 0 || uint64(pr.Number) > maxPRNumber || !policy.AuthorAllowed(pr.User.Login) {
			continue
		}
		found = append(found, candidate{repo, uint64(pr.Number)})
	}
	return found, nil
}

// rotate starts at the first key after the cursor and never wraps inside one firing, so each rotation reaches every pull request once.
func rotate(all []candidate, cursor string) []candidate {
	after, ok := parseCursor(cursor)
	if !ok {
		return all
	}
	i, _ := slices.BinarySearchFunc(all, after, compareCandidates)
	if i < len(all) && all[i] == after {
		i++
	}
	if i == len(all) {
		return all
	}
	return all[i:]
}
