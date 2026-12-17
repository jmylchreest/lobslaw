package github

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/egress"
)

// OpenCommitArchive opens the source archive and returns the Git tree SHA reported
// for the full commit SHA. The caller must close the body and verify its contents.
func (s *Service) OpenCommitArchive(ctx context.Context, owner, repo, sha string) (io.ReadCloser, string, error) {
	if !validSHA(sha) {
		return nil, "", errors.New("github: full commit SHA required")
	}
	sha = strings.ToLower(sha)
	path, token, err := s.repository(ctx, owner, repo)
	if err != nil {
		return nil, "", err
	}
	var commit struct {
		SHA  string `json:"sha"`
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if _, err := s.readJSON(ctx, path+"/git/commits/"+sha, token, &commit); err != nil {
		return nil, "", err
	}
	if !strings.EqualFold(commit.SHA, sha) || !validSHA(commit.Tree.SHA) {
		return nil, "", errors.New("github: commit archive metadata did not match the requested commit")
	}
	body, err := s.openTarball(ctx, path+"/tarball/"+sha, token)
	return body, strings.ToLower(commit.Tree.SHA), err
}

func (s *Service) openTarball(ctx context.Context, path, token string) (io.ReadCloser, error) {
	client := *s.client // Keep the connector's egress, timeout and no-redirect policy.
	client.Jar = nil
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(s.cfg.APIBaseURL, "/")+path, nil)
	if err != nil {
		return nil, errors.New("github: invalid archive request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return nil, archiveRequestError(ctx)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusFound {
		return nil, fmt.Errorf("github: archive endpoint returned HTTP %d", resp.StatusCode)
	}
	loc, err := resp.Location()
	if err != nil || loc.Scheme != "https" || loc.Host != egress.GitHubArchiveHost || loc.User != nil {
		return nil, errors.New("github: archive redirect destination refused")
	}
	// Build a new request from scratch. The signed URL is itself sensitive, so
	// neither it nor the underlying HTTP error is returned to callers.
	download, err := http.NewRequestWithContext(ctx, http.MethodGet, loc.String(), nil)
	if err != nil {
		return nil, errors.New("github: invalid archive download request")
	}
	download.Header.Set("Accept-Encoding", "identity")
	archive, err := client.Do(download)
	if err != nil {
		return nil, archiveRequestError(ctx)
	}
	if archive.StatusCode != http.StatusOK {
		_ = archive.Body.Close()
		return nil, fmt.Errorf("github: archive download returned HTTP %d", archive.StatusCode)
	}
	if archive.Uncompressed || archive.Header.Get("Content-Encoding") != "" {
		_ = archive.Body.Close()
		return nil, errors.New("github: unexpected archive content encoding")
	}
	return archive.Body, nil
}

func archiveRequestError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New("github: archive request failed")
}
