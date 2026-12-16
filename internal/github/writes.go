package github

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jmylchreest/lobslaw/internal/httpbody"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// InlineComment addresses one line of the diff at CommitID; GitHub validates it.
type InlineComment struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Side string `json:"side"`
	Body string `json:"body"`
}
type ReviewInput struct {
	Event    string          `json:"event"`
	Body     string          `json:"body,omitempty"`
	CommitID string          `json:"commit_id,omitempty"`
	Comments []InlineComment `json:"comments,omitempty"`
}
type WriteResult struct {
	ID     int64  `json:"id,omitempty"`
	SHA    string `json:"sha,omitempty"`
	Merged bool   `json:"merged,omitempty"`
	URL    string `json:"html_url,omitempty"`
	User   Actor  `json:"user"`
	Branch string `json:"branch,omitempty"`
	Number int    `json:"number,omitempty"`
	Object struct {
		SHA string `json:"sha,omitempty"`
	} `json:"object,omitzero"`
}

func validSHA(sha string) bool {
	if len(sha) != headSHABytes {
		return false
	}
	_, err := hex.DecodeString(sha)
	return err == nil
}
func validBody(body string) bool {
	return strings.TrimSpace(body) != "" && len(body) <= MaxWriteBytes && utf8.ValidString(body)
}

func (s *Service) writeRepository(ctx context.Context, owner, repo string, number int) (string, string, error) {
	if number <= 0 {
		return "", "", errors.New("github: positive issue or pull request number required")
	}
	return s.writeRepositoryRoot(ctx, owner, repo)
}

func (s *Service) writeRepositoryRoot(ctx context.Context, owner, repo string) (string, string, error) {
	root, token, err := s.repository(ctx, owner, repo)
	if err != nil {
		return "", "", err
	}
	credCtx, key, err := credentialContext(ctx)
	if err != nil {
		return "", "", err
	}
	p, err := s.cfg.Credentials.Get(credCtx, "github", key)
	var status Status
	if err != nil || p == nil || json.Unmarshal(p.ConnectorData, &status) != nil || !status.WriteAccess {
		return "", "", errors.New("github: writes need a reconnect after the app's write permissions are enabled; reconnect with /github connect")
	}
	if s.cfg.Audit == nil {
		return "", "", errors.New("github: write audit unavailable")
	}
	return root, token, nil
}

func (s *Service) Comment(ctx context.Context, owner, repo string, number int, body string) (WriteResult, error) {
	if !validBody(body) {
		return WriteResult{}, errors.New("github: nonempty bounded comment body required")
	}
	root, token, err := s.writeRepository(ctx, owner, repo, number)
	if err != nil {
		return WriteResult{}, err
	}
	return s.write(ctx, http.MethodPost, fmt.Sprintf("%s/issues/%d/comments", root, number), token, "comment", owner, repo, number, struct {
		Body string `json:"body"`
	}{Body: body}, nil)
}

func (s *Service) Review(ctx context.Context, owner, repo string, number int, input ReviewInput) (WriteResult, error) {
	if input.Event != "COMMENT" && input.Event != "APPROVE" && input.Event != "REQUEST_CHANGES" {
		return WriteResult{}, errors.New("github: review event must be COMMENT, APPROVE or REQUEST_CHANGES")
	}
	if len(input.Body) > MaxWriteBytes || !utf8.ValidString(input.Body) || len(input.Comments) > MaxInlineComments {
		return WriteResult{}, errors.New("github: review exceeds limit")
	}
	if input.Event != "APPROVE" && !validBody(input.Body) {
		return WriteResult{}, errors.New("github: review body required for COMMENT and REQUEST_CHANGES")
	}
	if input.CommitID != "" && !validSHA(input.CommitID) {
		return WriteResult{}, errors.New("github: full review commit SHA required")
	}
	if len(input.Comments) > 0 && input.CommitID == "" {
		return WriteResult{}, errors.New("github: commit_id required for inline comments")
	}
	if input.Event != "COMMENT" && input.CommitID == "" {
		return WriteResult{}, errors.New("github: commit_id required for APPROVE and REQUEST_CHANGES reviews")
	}
	for _, c := range input.Comments {
		if err := validateFilePath(c.Path); err != nil {
			return WriteResult{}, err
		}
		if c.Line <= 0 || (c.Side != "LEFT" && c.Side != "RIGHT") || !validBody(c.Body) {
			return WriteResult{}, errors.New("github: inline comment needs a positive diff line, LEFT or RIGHT side and bounded body")
		}
	}
	root, token, err := s.writeRepository(ctx, owner, repo, number)
	if err != nil {
		return WriteResult{}, err
	}
	if input.CommitID != "" {
		if err := s.requireHead(ctx, root, token, number, input.CommitID, "reviewing"); err != nil {
			return WriteResult{}, err
		}
	}
	return s.write(ctx, http.MethodPost, fmt.Sprintf("%s/pulls/%d/reviews", root, number), token, "review", owner, repo, number, input, nil)
}

func (s *Service) requireHead(ctx context.Context, root, token string, number int, want, action string) error {
	var pr struct {
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if _, err := s.readJSON(ctx, fmt.Sprintf("%s/pulls/%d", root, number), token, &pr); err != nil {
		return err
	}
	if pr.Head.SHA != want {
		return fmt.Errorf("github: pull request head changed; review the new head before %s", action)
	}
	return nil
}

func (s *Service) Merge(ctx context.Context, owner, repo string, number int, expectedHead, decision string) (WriteResult, error) {
	if !validSHA(expectedHead) {
		return WriteResult{}, errors.New("github: full expected head SHA required")
	}
	if !validBody(decision) {
		return WriteResult{}, errors.New("github: bounded recorded merge decision required")
	}
	root, token, err := s.writeRepository(ctx, owner, repo, number)
	if err != nil {
		return WriteResult{}, err
	}
	if err := s.requireHead(ctx, root, token, number, expectedHead, "merging"); err != nil {
		return WriteResult{}, err
	}
	input := struct {
		SHA    string `json:"sha"`
		Method string `json:"merge_method"`
	}{SHA: expectedHead, Method: "squash"}
	// GitHub checks sha atomically with the merge, closing the race after the read.
	return s.write(ctx, http.MethodPut, fmt.Sprintf("%s/pulls/%d/merge", root, number), token, "merge", owner, repo, number, input, []string{expectedHead, decision})
}

func (s *Service) write(ctx context.Context, method, path, token, action, owner, repo string, number int, input any, decision []string) (WriteResult, error) {
	data, err := json.Marshal(input)
	if err != nil || len(data) > MaxWriteBytes {
		return WriteResult{}, errors.New("github: write request exceeds limit")
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(s.cfg.APIBaseURL, "/")+path, bytes.NewReader(data))
	if err != nil {
		return WriteResult{}, errors.New("github: invalid write request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", JSONAccept)
	req.Header.Set("Content-Type", "application/json")
	id, _ := turn.IdentityFrom(ctx)
	entry := types.AuditEntry{ActorScope: id.Principal.String(), Action: "github:" + action, Target: strings.ToLower(owner+"/"+repo) + "#" + strconv.Itoa(number), Effect: types.EffectRequireConfirmation, Argv: decision}
	if number == 0 {
		entry.Target = strings.ToLower(owner + "/" + repo)
	}
	if err := s.cfg.Audit(ctx, entry); err != nil {
		return WriteResult{}, errors.New("github: could not record write decision; nothing sent")
	}
	out, writeErr := s.sendWrite(req, path)
	entry.Effect = types.EffectDeny
	if writeErr == nil {
		entry.Effect = types.EffectAllow
		entry.ResultHash = out.SHA
		if out.Object.SHA != "" {
			entry.ResultHash = out.Object.SHA
		}
		if out.Number > 0 {
			entry.Target += "#" + strconv.Itoa(out.Number)
		}
		if out.ID > 0 {
			entry.ResultHash = strconv.FormatInt(out.ID, 10)
		}
	}
	// A cancelled request may have reached GitHub: audit it detached and never retry.
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), requestTimeout)
	defer cancel()
	if err := s.cfg.Audit(auditCtx, entry); err != nil {
		return out, errors.New("github: write outcome could not be audited; action may have completed, inspect GitHub before retrying")
	}
	return out, writeErr
}

func (s *Service) sendWrite(req *http.Request, path string) (WriteResult, error) {
	resp, err := s.client.Do(req)
	if err != nil {
		return WriteResult{}, errors.New("github: write outcome unknown; inspect GitHub before retrying")
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusCreated, http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return WriteResult{}, errors.New("github: write refused; check app write permissions and reconnect with /github connect")
	case http.StatusConflict:
		return WriteResult{}, errors.New("github: head changed; nothing merged")
	default:
		return WriteResult{}, fmt.Errorf("github: write returned HTTP %d; inspect GitHub before retrying", resp.StatusCode)
	}
	data, err := httpbody.Read(resp.Body, responseLimit)
	if err != nil {
		return WriteResult{}, errors.New("github: write response unavailable; inspect GitHub before retrying")
	}
	var out WriteResult
	if json.Unmarshal(data, &out) != nil || !verifiedWriteResult(path, out) {
		return WriteResult{}, errors.New("github: write result unverified; inspect GitHub before retrying")
	}
	return out, nil
}

func verifiedWriteResult(path string, out WriteResult) bool {
	parts := strings.SplitN(path, "/", repositoryRouteParts)
	if len(parts) != repositoryRouteParts {
		return false
	}
	switch parts[4] {
	case "git/blobs", "git/trees", "git/commits":
		return validSHA(out.SHA)
	case "pulls":
		return out.ID > 0 && out.Number > 0 && out.URL != ""
	}
	if parts[4] == "git/refs" || strings.HasPrefix(parts[4], "git/refs/heads/") {
		return validSHA(out.Object.SHA)
	}
	return out.ID > 0 || out.Merged && out.SHA != ""
}
