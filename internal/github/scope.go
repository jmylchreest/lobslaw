package github

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// ErrRepositoryExcluded lets bounded inventory omit repositories denied by caller policy.
var ErrRepositoryExcluded = errors.New("github: repository is outside the caller’s GitHub scope")

func (s *Service) scopeLogin(ctx context.Context) (string, error) {
	ctx, key, err := credentialContext(ctx)
	if err != nil {
		return "", err
	}
	p, err := s.cfg.Credentials.Get(ctx, "github", key)
	var status Status
	if err != nil || p == nil || json.Unmarshal(p.ConnectorData, &status) != nil || !validSegment(status.Login) {
		return "", errors.New("github: connection login unavailable; reconnect with /github connect")
	}
	return status.Login, nil
}

func (s *Service) inScope(login, owner, repo string) bool {
	if matchesRepository(s.cfg.Exclude, owner, repo) {
		return false
	}
	return strings.EqualFold(login, owner) || matchesRepository(s.cfg.Include, owner, repo)
}

// ownerInScope reports whether any repository owned by owner could be in scope.
func (s *Service) ownerInScope(login, owner string) bool {
	if slices.ContainsFunc(s.cfg.Exclude, func(p string) bool { return strings.EqualFold(p, owner+"/*") }) {
		return false
	}
	if strings.EqualFold(login, owner) {
		return true
	}
	return slices.ContainsFunc(s.cfg.Include, func(p string) bool {
		patternOwner, _, _ := strings.Cut(p, "/")
		return strings.EqualFold(patternOwner, owner)
	})
}

func matchesRepository(patterns []string, owner, repo string) bool {
	for _, pattern := range patterns {
		patternOwner, patternRepo, _ := strings.Cut(pattern, "/")
		if strings.EqualFold(patternOwner, owner) && (patternRepo == "*" || strings.EqualFold(patternRepo, repo)) {
			return true
		}
	}
	return false
}
