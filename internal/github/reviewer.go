package github

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

// Page contains one bounded page; a truncated page is never evidence of absence.
type Page[T any] struct {
	Items     []T  `json:"items"`
	Truncated bool `json:"truncated"`
}

type Actor struct {
	Login string `json:"login"`
}
type Commit struct {
	SHA    string `json:"sha"`
	URL    string `json:"html_url"`
	Commit struct {
		Message string `json:"message"`
	} `json:"commit"`
}
type Review struct {
	SubmittedAt string `json:"submitted_at,omitempty"`
	ID          int64  `json:"id"`
	User        Actor  `json:"user"`
	Body        string `json:"body"`
	State       string `json:"state"`
	CommitID    string `json:"commit_id"`
	URL         string `json:"html_url"`
}
type Comment struct {
	CreatedAt string `json:"created_at,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
	ID        int64  `json:"id"`
	User      Actor  `json:"user"`
	Body      string `json:"body"`
	Path      string `json:"path,omitempty"`
	Line      int    `json:"line,omitempty"`
	Side      string `json:"side,omitempty"`
	CommitID  string `json:"commit_id,omitempty"`
	URL       string `json:"html_url"`
}
type Comments struct {
	Discussion []Comment `json:"discussion"`
	Inline     []Comment `json:"inline"`
	Truncated  bool      `json:"truncated"`
}
type CheckRun struct {
	StartedAt   string `json:"started_at,omitempty"`
	CompletedAt string `json:"completed_at,omitempty"`
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Status      string `json:"status"`
	Conclusion  string `json:"conclusion"`
	URL         string `json:"html_url"`
	Output      struct {
		Title   string `json:"title"`
		Summary string `json:"summary"`
		Text    string `json:"text"`
	} `json:"output"`
}
type CheckRuns struct {
	Total     int        `json:"total_count"`
	CheckRuns []CheckRun `json:"check_runs"`
	Truncated bool       `json:"truncated"`
}
type CommitStatus struct {
	CreatedAt   string `json:"created_at,omitempty"`
	UpdatedAt   string `json:"updated_at,omitempty"`
	ID          int64  `json:"id"`
	State       string `json:"state"`
	Context     string `json:"context"`
	Description string `json:"description"`
	URL         string `json:"target_url"`
}
type CombinedStatus struct {
	State     string         `json:"state"`
	SHA       string         `json:"sha"`
	Total     int            `json:"total_count"`
	Statuses  []CommitStatus `json:"statuses"`
	Truncated bool           `json:"truncated"`
}
type Comparison struct {
	Status       string        `json:"status"`
	AheadBy      int           `json:"ahead_by"`
	BehindBy     int           `json:"behind_by"`
	TotalCommits int           `json:"total_commits"`
	Commits      []Commit      `json:"commits"`
	Files        []ChangedFile `json:"files"`
	Truncated    bool          `json:"truncated"`
}

func validRef(ref string) bool {
	if ref == "" || len(ref) > maxRefBytes || strings.Contains(ref, "..") || strings.ContainsFunc(ref, unicode.IsControl) {
		return false
	}
	for part := range strings.SplitSeq(ref, "/") {
		if part == "." || part == "" {
			return false
		}
	}
	return true
}

func (s *Service) refResource(ctx context.Context, owner, repo, ref string) (string, string, error) {
	if !validRef(ref) {
		return "", "", errors.New("github: bounded ref required")
	}
	root, token, err := s.repository(ctx, owner, repo)
	return root + "/commits/" + url.PathEscape(ref), token, err
}

func (s *Service) CheckRuns(ctx context.Context, owner, repo, ref string) (CheckRuns, error) {
	out := CheckRuns{CheckRuns: []CheckRun{}}
	root, token, err := s.refResource(ctx, owner, repo, ref)
	if err != nil {
		return out, err
	}
	more, err := s.readJSON(ctx, root+"/check-runs?per_page="+strconv.Itoa(MaxReviewItems), token, &out)
	if err != nil {
		return CheckRuns{}, err
	}
	if len(out.CheckRuns) > MaxReviewItems {
		return CheckRuns{}, errors.New("github: check run response exceeded limit")
	}
	out.Truncated = more || out.Total > len(out.CheckRuns)
	return out, nil
}

func (s *Service) CombinedStatus(ctx context.Context, owner, repo, ref string) (CombinedStatus, error) {
	out := CombinedStatus{Statuses: []CommitStatus{}}
	root, token, err := s.refResource(ctx, owner, repo, ref)
	if err != nil {
		return out, err
	}
	more, err := s.readJSON(ctx, root+"/status?per_page="+strconv.Itoa(MaxReviewItems), token, &out)
	if err != nil {
		return CombinedStatus{}, err
	}
	if len(out.Statuses) > MaxReviewItems {
		return CombinedStatus{}, errors.New("github: status response exceeded limit")
	}
	out.Truncated = more || out.Total > len(out.Statuses)
	return out, nil
}

func readPage[T any](ctx context.Context, s *Service, path, token string) (Page[T], error) {
	out := Page[T]{Items: []T{}}
	more, err := s.readJSON(ctx, path+"?per_page="+strconv.Itoa(MaxReviewItems), token, &out.Items)
	if err != nil {
		return Page[T]{}, err
	}
	if len(out.Items) > MaxReviewItems {
		return Page[T]{}, errors.New("github: review response exceeded limit")
	}
	out.Truncated = more
	return out, nil
}

func (s *Service) numberedRepository(ctx context.Context, owner, repo string, number int) (string, string, error) {
	if number <= 0 {
		return "", "", errors.New("github: positive issue or pull request number required")
	}
	return s.repository(ctx, owner, repo)
}

func (s *Service) PullRequestCommits(ctx context.Context, owner, repo string, number int) (Page[Commit], error) {
	root, token, err := s.numberedRepository(ctx, owner, repo, number)
	if err != nil {
		return Page[Commit]{}, err
	}
	return readPage[Commit](ctx, s, fmt.Sprintf("%s/pulls/%d/commits", root, number), token)
}

func (s *Service) PullRequestReviews(ctx context.Context, owner, repo string, number int) (Page[Review], error) {
	root, token, err := s.numberedRepository(ctx, owner, repo, number)
	if err != nil {
		return Page[Review]{}, err
	}
	return readPage[Review](ctx, s, fmt.Sprintf("%s/pulls/%d/reviews", root, number), token)
}

func (s *Service) PullRequestComments(ctx context.Context, owner, repo string, number int) (Comments, error) {
	root, token, err := s.numberedRepository(ctx, owner, repo, number)
	if err != nil {
		return Comments{}, err
	}
	discussion, err := readPage[Comment](ctx, s, fmt.Sprintf("%s/issues/%d/comments", root, number), token)
	if err != nil {
		return Comments{}, err
	}
	inline, err := readPage[Comment](ctx, s, fmt.Sprintf("%s/pulls/%d/comments", root, number), token)
	if err != nil {
		return Comments{}, err
	}
	return Comments{Discussion: discussion.Items, Inline: inline.Items, Truncated: discussion.Truncated || inline.Truncated}, nil
}

func (s *Service) Compare(ctx context.Context, owner, repo, base, head string) (Comparison, error) {
	out := Comparison{Commits: []Commit{}, Files: []ChangedFile{}}
	if !validRef(base) || !validRef(head) {
		return out, errors.New("github: bounded base and head refs required")
	}
	root, token, err := s.repository(ctx, owner, repo)
	if err != nil {
		return out, err
	}
	more, err := s.readJSON(ctx, root+"/compare/"+url.PathEscape(base)+"..."+url.PathEscape(head)+"?per_page="+strconv.Itoa(MaxReviewItems), token, &out)
	if err != nil {
		return Comparison{}, err
	}
	out.Truncated = more || out.TotalCommits > len(out.Commits) || len(out.Files) > MaxChangedFiles
	if len(out.Commits) > MaxReviewItems {
		return Comparison{}, errors.New("github: comparison response exceeded commit limit")
	}
	if len(out.Files) > MaxChangedFiles {
		out.Files = out.Files[:MaxChangedFiles]
	}
	return out, nil
}
