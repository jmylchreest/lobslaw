package github

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/turn"
)

type CommitFile struct {
	Path    string  `json:"path"`
	Content *string `json:"content,omitempty"`
	Delete  bool    `json:"delete,omitempty"`
}

type treeEntry struct {
	Path string  `json:"path"`
	Mode string  `json:"mode"`
	Type string  `json:"type"`
	SHA  *string `json:"sha"`
}

type branchState struct {
	Protected *bool `json:"protected"`
	Commit    struct {
		SHA string `json:"sha"`
	} `json:"commit"`
}

func branchPrefix(ctx context.Context) (string, error) {
	if _, _, err := credentialContext(ctx); err != nil {
		return "", err
	}
	id, _ := turn.IdentityFrom(ctx)
	if !id.Principal.IsBot() && !strings.HasPrefix(id.Principal.String(), identity.KindUser+":") {
		return "", errors.New("github: engineer writes require an owner or Hob")
	}
	caller := id.Principal.ID()
	if caller == "" || len(caller) > MaxBranchBytes {
		return "", errors.New("github: bounded caller identity required")
	}
	var safe strings.Builder
	for i := range len(caller) {
		b := caller[i]
		if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-' {
			safe.WriteByte(b)
		} else {
			// Escaping underscores too keeps distinct caller IDs from sharing a prefix.
			safe.WriteByte('_')
			safe.WriteString(hex.EncodeToString([]byte{b}))
		}
	}
	if id.Principal.IsBot() {
		return fmt.Sprintf(BranchPrefixFormat, safe.String()), nil
	}
	// Escaped IDs never contain "_u", so no bot ID can reach the user namespace.
	return fmt.Sprintf(BranchPrefixFormat, userBranchSpace+"/"+safe.String()), nil
}

func branchPath(branch string) string {
	parts := strings.Split(branch, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

func validBranch(branch string) bool {
	if !utf8.ValidString(branch) || branch == "@" || len(branch) > MaxBranchBytes || !validRef(branch) {
		return false
	}
	if strings.HasPrefix(branch, "-") || strings.HasSuffix(branch, ".") || strings.Contains(branch, "@{") || strings.ContainsAny(branch, " ~^:?*[\\") {
		return false
	}
	for part := range strings.SplitSeq(branch, "/") {
		if strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

func ownBranch(ctx context.Context, branch string) error {
	prefix, err := branchPrefix(ctx)
	if err != nil {
		return err
	}
	if !validBranch(branch) || !strings.HasPrefix(branch, prefix) || !validBranch(strings.TrimPrefix(branch, prefix)) {
		return errors.New("github: branch must be under the caller's own " + prefix + " prefix")
	}
	return nil
}

func (s *Service) CreateBranch(ctx context.Context, owner, repo, suffix, baseSHA string) (WriteResult, error) {
	prefix, err := branchPrefix(ctx)
	if err != nil {
		return WriteResult{}, err
	}
	branch := prefix + suffix
	if !validBranch(suffix) || !validBranch(branch) || !validSHA(baseSHA) || strings.HasPrefix(suffix, "refs/") || strings.HasPrefix(suffix, "hob/") {
		return WriteResult{}, errors.New("github: valid branch suffix and full base SHA required")
	}
	root, token, err := s.writeRepositoryRoot(ctx, owner, repo)
	if err != nil {
		return WriteResult{}, err
	}
	input := struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	}{Ref: "refs/heads/" + branch, SHA: baseSHA}
	out, err := s.write(ctx, http.MethodPost, root+"/git/refs", token, "create_branch", owner, repo, 0, input, []string{branch, baseSHA})
	out.Branch, out.SHA = branch, out.Object.SHA
	return out, err
}

func textContent(content string) bool {
	return utf8.ValidString(content) && !strings.ContainsFunc(content, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' })
}

func validateCommitFiles(files []CommitFile) error {
	if len(files) == 0 || len(files) > MaxCommitFiles {
		return errors.New("github: commit file count exceeds limit or is empty")
	}
	seen := make(map[string]bool, len(files))
	total := 0
	for _, file := range files {
		if err := validateFilePath(file.Path); err != nil {
			return err
		}
		if len(file.Path) > MaxCommitPathBytes || strings.ContainsAny(file.Path, "\\:") || !utf8.ValidString(file.Path) {
			return errors.New("github: valid bounded relative commit path required")
		}
		for segment := range strings.SplitSeq(file.Path, "/") {
			if strings.EqualFold(segment, ".git") {
				return errors.New("github: .git path segments are forbidden")
			}
		}
		if seen[file.Path] || file.Delete == (file.Content != nil) {
			return errors.New("github: unique paths with either content or delete:true required")
		}
		seen[file.Path] = true
		total += len(file.Path)
		if file.Content != nil {
			if !textContent(*file.Content) {
				return errors.New("github: commit content must be UTF-8 text")
			}
			total += len(*file.Content)
		}
		if total > MaxCommitBytes {
			return errors.New("github: commit files exceed total byte limit")
		}
	}
	return nil
}

func (s *Service) checkedBranch(ctx context.Context, root, token, branch, expectedHead string, writable bool) error {
	var metadata struct {
		DefaultBranch string `json:"default_branch"`
	}
	if writable {
		if _, err := s.readJSON(ctx, root, token, &metadata); err != nil {
			return err
		}
		if metadata.DefaultBranch == "" || branch == metadata.DefaultBranch {
			return errors.New("github: commits to the default branch are forbidden")
		}
	}
	var state branchState
	if _, err := s.readJSON(ctx, root+"/branches/"+branchPath(branch), token, &state); err != nil {
		return err
	}
	if writable && (state.Protected == nil || *state.Protected) {
		return errors.New("github: protected or unverified branches cannot be committed")
	}
	if state.Commit.SHA != expectedHead {
		return errors.New("github: branch head changed; inspect the new head before writing")
	}
	return nil
}

func (s *Service) Commit(ctx context.Context, owner, repo, branch, expectedHead, message string, files []CommitFile) (WriteResult, error) {
	if err := ownBranch(ctx, branch); err != nil {
		return WriteResult{}, err
	}
	if !validSHA(expectedHead) || !validBody(message) {
		return WriteResult{}, errors.New("github: full expected head SHA and bounded commit message required")
	}
	if err := validateCommitFiles(files); err != nil {
		return WriteResult{}, err
	}
	entries := make([]treeEntry, 0, len(files))
	for _, file := range files {
		entry := treeEntry{Path: file.Path, Mode: gitFileMode, Type: "blob"}
		if !file.Delete {
			entry.SHA = new(expectedHead)
		}
		entries = append(entries, entry)
	}
	tree := struct {
		Base string      `json:"base_tree"`
		Tree []treeEntry `json:"tree"`
	}{Base: expectedHead, Tree: entries}
	commit := struct {
		Message string   `json:"message"`
		Tree    string   `json:"tree"`
		Parents []string `json:"parents"`
	}{Message: message, Tree: expectedHead, Parents: []string{expectedHead}}
	// Preflight every encoded request before the first blob can leave orphaned objects.
	for _, input := range []any{tree, commit} {
		if err := boundedWriteInput(input); err != nil {
			return WriteResult{}, err
		}
	}
	for _, file := range files {
		if file.Content != nil {
			if err := boundedWriteInput(blobInput(*file.Content)); err != nil {
				return WriteResult{}, err
			}
		}
	}
	root, token, err := s.writeRepositoryRoot(ctx, owner, repo)
	if err != nil {
		return WriteResult{}, err
	}
	if err := s.checkedBranch(ctx, root, token, branch, expectedHead, true); err != nil {
		return WriteResult{}, err
	}
	var parent struct {
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if _, err := s.readJSON(ctx, root+"/git/commits/"+expectedHead, token, &parent); err != nil {
		return WriteResult{}, err
	}
	if !validSHA(parent.Tree.SHA) {
		return WriteResult{}, errors.New("github: parent tree unavailable")
	}
	decision := []string{branch, expectedHead}
	for i, file := range files {
		if file.Delete {
			continue
		}
		blob, err := s.write(ctx, http.MethodPost, root+"/git/blobs", token, "commit", owner, repo, 0, blobInput(*file.Content), decision)
		if err != nil {
			return WriteResult{}, err
		}
		entries[i].SHA = new(blob.SHA)
	}
	tree.Base = parent.Tree.SHA
	out, err := s.write(ctx, http.MethodPost, root+"/git/trees", token, "commit", owner, repo, 0, tree, decision)
	if err != nil {
		return WriteResult{}, err
	}
	commit.Tree = out.SHA
	out, err = s.write(ctx, http.MethodPost, root+"/git/commits", token, "commit", owner, repo, 0, commit, decision)
	if err != nil {
		return WriteResult{}, err
	}
	if err := s.checkedBranch(ctx, root, token, branch, expectedHead, true); err != nil {
		return WriteResult{}, err
	}
	input := struct {
		SHA   string `json:"sha"`
		Force bool   `json:"force"`
	}{SHA: out.SHA, Force: false}
	decision = append(decision, out.SHA)
	out, err = s.write(ctx, http.MethodPatch, root+"/git/refs/heads/"+branchPath(branch), token, "commit", owner, repo, 0, input, decision)
	out.Branch, out.SHA = branch, out.Object.SHA
	return out, err
}

func blobInput(content string) map[string]string {
	return map[string]string{"content": content, "encoding": "utf-8"}
}

func boundedWriteInput(input any) error {
	data, err := json.Marshal(input)
	if err != nil || len(data) > MaxWriteBytes {
		return errors.New("github: write request exceeds limit")
	}
	return nil
}

func (s *Service) OpenPullRequest(ctx context.Context, owner, repo, branch, base, expectedHead, title, body string) (WriteResult, error) {
	if err := ownBranch(ctx, branch); err != nil {
		return WriteResult{}, err
	}
	if !validBranch(base) || !validSHA(expectedHead) || !validBody(title) || len(body) > MaxWriteBytes || !utf8.ValidString(body) {
		return WriteResult{}, errors.New("github: valid base, full expected head SHA and bounded title and body required")
	}
	input := struct {
		Head  string `json:"head"`
		Base  string `json:"base"`
		Title string `json:"title"`
		Body  string `json:"body"`
	}{Head: branch, Base: base, Title: title, Body: body}
	if err := boundedWriteInput(input); err != nil {
		return WriteResult{}, err
	}
	root, token, err := s.writeRepositoryRoot(ctx, owner, repo)
	if err != nil {
		return WriteResult{}, err
	}
	var baseState branchState
	if _, err := s.readJSON(ctx, root+"/branches/"+branchPath(base), token, &baseState); err != nil {
		return WriteResult{}, err
	}
	if !validSHA(baseState.Commit.SHA) {
		return WriteResult{}, errors.New("github: base branch unavailable")
	}
	if err := s.checkedBranch(ctx, root, token, branch, expectedHead, false); err != nil {
		return WriteResult{}, err
	}
	return s.write(ctx, http.MethodPost, root+"/pulls", token, "open_pull_request", owner, repo, 0, input, []string{branch, base, expectedHead})
}
