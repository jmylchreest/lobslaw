package github

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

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

func matchesRepository(patterns []string, owner, repo string) bool {
	for _, pattern := range patterns {
		patternOwner, patternRepo, _ := strings.Cut(pattern, "/")
		if strings.EqualFold(patternOwner, owner) && (patternRepo == "*" || strings.EqualFold(patternRepo, repo)) {
			return true
		}
	}
	return false
}
