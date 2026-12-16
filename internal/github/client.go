package github

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jmylchreest/lobslaw/internal/httpbody"
)

type headerTransport struct {
	base http.RoundTripper
}

// RoundTrip sends a request with the required GitHub API headers.
func (t headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("X-GitHub-Api-Version", APIVersion)
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", JSONAccept)
	}
	return t.base.RoundTrip(req)
}

func (s *Service) request(ctx context.Context, path, token, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(s.cfg.APIBaseURL, "/")+path, nil)
	if err != nil {
		return nil, errors.New("github: invalid request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", accept)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, errors.New("github: request failed")
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusUnauthorized:
			return nil, errors.New("github: GitHub rejected the connection; reconnect with /github connect")
		case http.StatusNotFound:
			if strings.HasPrefix(path, "/repos/") {
				resource := "repository"
				route, _, _ := strings.Cut(path, "?")
				parts := strings.Split(route, "/")
				if len(parts) > 4 && parts[4] == "contents" {
					resource = "file"
				} else if len(parts) > 5 && parts[4] == "pulls" {
					resource = "pull request"
				}
				return nil, fmt.Errorf("github: %s not found, or not granted to the GitHub App", resource)
			}
		}
		return nil, fmt.Errorf("github: provider returned HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

func (s *Service) readJSON(ctx context.Context, path, token string, out any) (bool, error) {
	link, err := s.readJSONLink(ctx, path, token, out)
	return strings.Contains(link, `rel="next"`), err
}

// readJSONLink decodes a bounded response and returns its raw Link header, which callers must only parse, never follow.
func (s *Service) readJSONLink(ctx context.Context, path, token string, out any) (string, error) {
	resp, err := s.request(ctx, path, token, JSONAccept)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := httpbody.Read(resp.Body, responseLimit)
	if err != nil {
		return "", errors.New("github: response exceeded limit or could not be read")
	}
	if json.Unmarshal(body, out) != nil {
		return "", errors.New("github: invalid provider response")
	}
	return resp.Header.Get("Link"), nil
}

// Repository describes an accessible GitHub repository.
type Repository struct {
	FullName    string `json:"full_name"`
	Description string `json:"description"`
	Private     bool   `json:"private"`
	URL         string `json:"html_url"`
}

// Repositories contains a bounded repository listing.
type Repositories struct {
	Repositories []Repository `json:"repositories"`
	Truncated    bool         `json:"truncated"`
}

// Repos lists in-scope repositories from the user's GitHub App installations.
func (s *Service) Repos(ctx context.Context) (Repositories, error) {
	login, err := s.scopeLogin(ctx)
	if err != nil {
		return Repositories{}, err
	}
	token, err := s.token(ctx)
	if err != nil {
		return Repositories{}, err
	}
	return s.repos(ctx, token, login)
}

func (s *Service) repos(ctx context.Context, token, login string) (Repositories, error) {
	out := Repositories{Repositories: []Repository{}}
	var installations struct {
		Total         int `json:"total_count"`
		Installations []struct {
			ID      int64 `json:"id"`
			Account struct {
				Login string `json:"login"`
			} `json:"account"`
		} `json:"installations"`
	}
	more, err := s.readJSON(ctx, "/user/installations?per_page="+strconv.Itoa(MaxInstallations), token, &installations)
	if err != nil {
		return out, err
	}
	if len(installations.Installations) > MaxInstallations {
		return out, errors.New("github: installation response exceeded limit")
	}
	out.Truncated = more || installations.Total > len(installations.Installations)
	seen := make(map[string]bool)
	for _, installation := range installations.Installations {
		if installation.ID <= 0 {
			return out, errors.New("github: invalid installation response")
		}
		// Skip accounts the scope can never admit, so listing costs no extra requests for them.
		if account := installation.Account.Login; account != "" && !s.ownerInScope(login, account) {
			continue
		}
		for pageNumber := 1; pageNumber <= MaxRepositories/pageSize; pageNumber++ {
			var page struct {
				Total        int          `json:"total_count"`
				Repositories []Repository `json:"repositories"`
			}
			path := fmt.Sprintf("/user/installations/%d/repositories?per_page=%d&page=%d", installation.ID, pageSize, pageNumber)
			more, err := s.readJSON(ctx, path, token, &page)
			if err != nil {
				return out, err
			}
			if len(page.Repositories) > pageSize {
				return out, errors.New("github: repository response exceeded limit")
			}
			for _, repo := range page.Repositories {
				owner, name, ok := strings.Cut(repo.FullName, "/")
				if !ok || !validSegment(owner) || !validSegment(name) || !s.inScope(login, owner, name) {
					continue
				}
				key := strings.ToLower(repo.FullName)
				if s.cfg.RepositoryAccess != nil {
					if err := s.cfg.RepositoryAccess(ctx, key); err != nil {
						if errors.Is(err, ErrRepositoryExcluded) {
							continue
						}
						return out, err
					}
				}
				if seen[key] {
					continue
				}
				if len(out.Repositories) == MaxRepositories {
					out.Truncated = true
					return out, nil
				}
				seen[key] = true
				out.Repositories = append(out.Repositories, repo)
			}
			more = more || page.Total > pageNumber*pageSize
			if !more {
				break
			}
			if pageNumber == MaxRepositories/pageSize {
				out.Truncated = true
			}
		}
	}
	return out, nil
}

func validSegment(s string) bool {
	if s == "" || s == "." || s == ".." || len(s) > maxRefBytes {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') && r != '-' && r != '_' && r != '.' {
			return false
		}
	}
	return true
}

func (s *Service) repository(ctx context.Context, owner, repo string) (string, string, error) {
	if !validSegment(owner) || !validSegment(repo) {
		return "", "", errors.New("github: valid owner and repo required")
	}
	login, err := s.scopeLogin(ctx)
	if err != nil {
		return "", "", err
	}
	if !s.inScope(login, owner, repo) {
		return "", "", errors.New("github: repository is outside this node's GitHub scope")
	}
	if s.cfg.RepositoryAccess != nil {
		if err := s.cfg.RepositoryAccess(ctx, strings.ToLower(owner+"/"+repo)); err != nil {
			return "", "", err
		}
	}
	token, err := s.token(ctx)
	if err != nil {
		return "", "", err
	}
	return "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo), token, nil
}

// PullRequestSummary contains the metadata needed to identify new or updated pull requests.
type PullRequestSummary struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	User   struct {
		Login string `json:"login"`
	} `json:"user"`
	Draft *bool `json:"draft,omitempty"`
	Head  struct {
		SHA  string `json:"sha"`
		Ref  string `json:"ref"`
		Repo *struct {
			FullName string `json:"full_name"`
		} `json:"repo,omitempty"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
		SHA string `json:"sha,omitempty"`
	} `json:"base"`
	State     string `json:"state,omitempty"`
	MergedAt  string `json:"merged_at,omitempty"`
	UpdatedAt string `json:"updated_at"`
	URL       string `json:"html_url"`
}

// PullRequests contains a bounded pull request listing.
type PullRequests struct {
	PullRequests []PullRequestSummary `json:"pull_requests"`
	Truncated    bool                 `json:"truncated"`
}

// PullRequests lists pull requests by most recently updated, defaulting to open.
func (s *Service) PullRequests(ctx context.Context, owner, repo, state string) (PullRequests, error) {
	return s.listPullRequests(ctx, owner, repo, state, "")
}

// PullRequestsFromBranch lists pull requests whose head is a branch of the same repository, so forks never match.
func (s *Service) PullRequestsFromBranch(ctx context.Context, owner, repo, state, branch string) (PullRequests, error) {
	if branch == "" || len(branch) > MaxBranchBytes || strings.ContainsFunc(branch, unicode.IsControl) || strings.Contains(branch, ":") {
		return PullRequests{PullRequests: []PullRequestSummary{}}, errors.New("github: valid head branch required")
	}
	return s.listPullRequests(ctx, owner, repo, state, owner+":"+branch)
}

func (s *Service) listPullRequests(ctx context.Context, owner, repo, state, head string) (PullRequests, error) {
	out := PullRequests{PullRequests: []PullRequestSummary{}}
	if state == "" {
		state = "open"
	}
	if state != "open" && state != "closed" && state != "all" {
		return out, errors.New("github: state must be open, closed or all")
	}
	path, token, err := s.repository(ctx, owner, repo)
	if err != nil {
		return out, err
	}
	path += "/pulls?state=" + state + "&sort=updated&direction=desc&per_page=" + strconv.Itoa(MaxPullRequests)
	if head != "" {
		path += "&head=" + url.QueryEscape(head)
	}
	more, err := s.readJSON(ctx, path, token, &out.PullRequests)
	if err != nil {
		return PullRequests{}, err
	}
	if len(out.PullRequests) > MaxPullRequests {
		return PullRequests{}, errors.New("github: pull request response exceeded limit")
	}
	out.Truncated = more
	return out, nil
}

// PullRequest contains pull request metadata and a bounded changed-file list.
type PullRequest struct {
	Number             int     `json:"number"`
	Title              string  `json:"title"`
	Body               string  `json:"body"`
	State              string  `json:"state"`
	URL                string  `json:"html_url"`
	ChangedFiles       int     `json:"changed_files"`
	User               Actor   `json:"user"`
	Draft              *bool   `json:"draft,omitempty"`
	RequestedReviewers []Actor `json:"requested_reviewers"`
	CreatedAt          string  `json:"created_at,omitempty"`
	UpdatedAt          string  `json:"updated_at,omitempty"`
	Head               struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		Ref  string `json:"ref"`
		SHA  string `json:"sha"`
		Repo struct {
			FullName      string `json:"full_name"`
			DefaultBranch string `json:"default_branch"`
		} `json:"repo"`
	} `json:"base"`
	Files     []ChangedFile `json:"files"`
	Truncated bool          `json:"truncated"`
}

// ChangedFile describes a file changed by a pull request.
type ChangedFile struct {
	Filename         string `json:"filename"`
	PreviousFilename string `json:"previous_filename,omitempty"`
	Status           string `json:"status"`
	Additions        int    `json:"additions"`
	Deletions        int    `json:"deletions"`
}

// PullRequest reads metadata and changed files for a pull request.
func (s *Service) PullRequest(ctx context.Context, owner, repo string, number int) (PullRequest, error) {
	var out PullRequest
	if number <= 0 {
		return out, errors.New("github: positive pull request number required")
	}
	path, token, err := s.repository(ctx, owner, repo)
	if err != nil {
		return out, err
	}
	path += "/pulls/" + strconv.Itoa(number)
	if _, err := s.readJSON(ctx, path, token, &out); err != nil {
		return out, err
	}
	if len(out.RequestedReviewers) > MaxReviewItems {
		return PullRequest{}, errors.New("github: requested-reviewer response exceeded limit")
	}
	var files []ChangedFile
	more, err := s.readJSON(ctx, path+"/files?per_page="+strconv.Itoa(MaxChangedFiles), token, &files)
	if err != nil {
		return PullRequest{}, err
	}
	if len(files) > MaxChangedFiles {
		return PullRequest{}, errors.New("github: changed-files response exceeded limit")
	}
	out.Files, out.Truncated = files, more || out.ChangedFiles > len(files)
	return out, nil
}

// Diff contains a bounded pull request diff.
type Diff struct {
	Diff      string `json:"diff"`
	Truncated bool   `json:"truncated"`
}

// PullRequestDiff reads a bounded unified diff for a pull request.
func (s *Service) PullRequestDiff(ctx context.Context, owner, repo string, number int, filePath string) (Diff, error) {
	if number <= 0 {
		return Diff{}, errors.New("github: positive pull request number required")
	}
	if filePath != "" {
		if err := validateFilePath(filePath); err != nil {
			return Diff{}, err
		}
	}
	path, token, err := s.repository(ctx, owner, repo)
	if err != nil {
		return Diff{}, err
	}
	resp, err := s.request(ctx, path+"/pulls/"+strconv.Itoa(number), token, DiffAccept)
	if err != nil {
		return Diff{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	var data []byte
	if filePath == "" {
		data, err = io.ReadAll(io.LimitReader(resp.Body, int64(s.cfg.MaxDiffBytes)+1))
	} else {
		data, err = readFileDiff(resp.Body, filePath, s.cfg.MaxDiffBytes)
	}
	if err != nil {
		return Diff{}, fmt.Errorf("github: could not read diff: %w", err)
	}
	out := Diff{Truncated: len(data) > s.cfg.MaxDiffBytes}
	if out.Truncated {
		data = data[:s.cfg.MaxDiffBytes]
	}
	out.Diff = strings.ToValidUTF8(string(data), "")
	if out.Truncated {
		out.Diff += diffTruncationMarker
	}
	return out, nil
}

// readFileDiff scans past other sections without retaining them. ReadSlice also
// bounds memory for arbitrarily long lines in unrelated or selected files.
func readFileDiff(r io.Reader, path string, limit int) ([]byte, error) {
	// Git can quote each path byte as a four-byte octal escape.
	reader := bufio.NewReaderSize(r, 8*maxPathBytes+32)
	var data []byte
	selected, lineStart := false, true
	for {
		line, err := reader.ReadSlice('\n')
		if lineStart && bytes.HasPrefix(line, []byte("diff --git ")) {
			if selected {
				return data, nil
			}
			selected = err != bufio.ErrBufferFull && diffHeaderMatches(string(line), path)
		}
		if selected {
			remaining := limit + 1 - len(data)
			data = append(data, line[:min(len(line), remaining)]...)
			if len(data) > limit {
				return data, nil
			}
		}
		if err == io.EOF {
			if selected {
				return data, nil
			}
			return nil, fmt.Errorf("path %q not found in pull request diff", path)
		}
		if err != nil && err != bufio.ErrBufferFull {
			return nil, err
		}
		lineStart = err != bufio.ErrBufferFull
	}
}

func diffHeaderMatches(header, path string) bool {
	header = strings.TrimSuffix(strings.TrimPrefix(header, "diff --git "), "\n")
	// Unquoted Git paths may contain spaces; try each separator between sides.
	for i := range header {
		if header[i] != ' ' {
			continue
		}
		left, right := header[:i], header[i+1:]
		if strings.HasPrefix(left, "\"") {
			var err error
			left, err = strconv.Unquote(left)
			if err != nil {
				continue
			}
		}
		if strings.HasPrefix(right, "\"") {
			var err error
			right, err = strconv.Unquote(right)
			if err != nil {
				continue
			}
		}
		if strings.HasPrefix(left, "a/") && strings.HasPrefix(right, "b/") &&
			(left[2:] == path || right[2:] == path) {
			return true
		}
	}
	return false
}

func validateFilePath(path string) error {
	if path == "" || len(path) > maxPathBytes || strings.HasPrefix(path, "/") || strings.ContainsFunc(path, unicode.IsControl) {
		return errors.New("github: valid relative path required")
	}
	for part := range strings.SplitSeq(path, "/") {
		if part == "" || part == "." || part == ".." {
			return errors.New("github: invalid file path")
		}
	}
	return nil
}

// File contains the path, revision and text of a regular repository file.
type File struct {
	Path    string `json:"path"`
	SHA     string `json:"sha"`
	Content string `json:"content"`
}

// File reads a regular text file at an optional ref.
func (s *Service) File(ctx context.Context, owner, repo, path, ref string) (File, error) {
	if err := validateFilePath(path); err != nil {
		return File{}, err
	}
	if len(ref) > maxRefBytes || strings.ContainsFunc(ref, unicode.IsControl) {
		return File{}, errors.New("github: valid relative path and bounded ref required")
	}
	parts := strings.Split(path, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	root, token, err := s.repository(ctx, owner, repo)
	if err != nil {
		return File{}, err
	}
	values := url.Values{}
	if ref != "" {
		values.Set("ref", ref)
	}
	var file struct {
		Type      string `json:"type"`
		Size      int    `json:"size"`
		Encoding  string `json:"encoding"`
		Content   string `json:"content"`
		SHA       string `json:"sha"`
		Target    string `json:"target"`
		Submodule string `json:"submodule_git_url"`
	}
	if _, err := s.readJSON(ctx, root+"/contents/"+strings.Join(parts, "/")+"?"+values.Encode(), token, &file); err != nil {
		return File{}, err
	}
	if file.Type != "file" || file.Target != "" || file.Submodule != "" {
		return File{}, errors.New("github: only regular files can be read")
	}
	if file.Size < 0 || file.Size > MaxFileBytes {
		return File{}, errors.New("github: file exceeds size limit")
	}
	if file.Encoding != "base64" {
		return File{}, errors.New("github: file encoding unavailable or file too large")
	}
	data, err := base64.StdEncoding.DecodeString(file.Content)
	if err != nil {
		return File{}, errors.New("github: invalid file encoding")
	}
	if len(data) > MaxFileBytes {
		return File{}, errors.New("github: file exceeds size limit")
	}
	if !utf8.Valid(data) || strings.ContainsFunc(string(data), func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' }) {
		return File{}, errors.New("github: only text files can be read")
	}
	return File{Path: path, SHA: file.SHA, Content: string(data)}, nil
}
