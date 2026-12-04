package config

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

// WithDefaults supplies the GitHub API origin when omitted.
func (c GitHubConfig) WithDefaults() GitHubConfig {
	if c.APIBaseURL == "" {
		c.APIBaseURL = DefaultGitHubAPIBaseURL
	}
	return c
}

// Validate checks the GitHub App client, HTTPS API URL and repository patterns.
func (c GitHubConfig) Validate() error {
	c = c.WithDefaults()
	if c.MaxDiffBytes != 0 && (c.MaxDiffBytes < 4<<10 || c.MaxDiffBytes > 1<<20) {
		return fmt.Errorf("%w: security.github.max_diff_bytes must be 0 or between 4096 and 1048576 bytes", types.ErrInvalidConfig)
	}
	u, err := url.Parse(c.APIBaseURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(u.Host, "*") {
		return fmt.Errorf("%w: security.github.api_base_url must be an HTTPS URL without credentials, query or fragment", types.ErrInvalidConfig)
	}
	if c.Enabled && strings.TrimSpace(c.ClientID) == "" {
		return fmt.Errorf("%w: security.github.client_id required when enabled", types.ErrInvalidConfig)
	}
	for _, scope := range []struct {
		key      string
		patterns []string
	}{
		{key: "include", patterns: c.Include},
		{key: "exclude", patterns: c.Exclude},
	} {
		for _, pattern := range scope.patterns {
			owner, name, ok := strings.Cut(pattern, "/")
			if !ok || !validGitHubScopeSegment(owner) || (name != "*" && !validGitHubScopeSegment(name)) {
				return fmt.Errorf("%w: security.github.%s requires exact owner/name or owner/* patterns", types.ErrInvalidConfig, scope.key)
			}
		}
	}
	return nil
}

func validGitHubScopeSegment(segment string) bool {
	if segment == "" || segment == "." || segment == ".." {
		return false
	}
	for _, r := range segment {
		if !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') && r != '-' && r != '_' && r != '.' {
			return false
		}
	}
	return true
}
