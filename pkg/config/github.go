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

// Validate checks the GitHub App client and HTTPS API URL.
func (c GitHubConfig) Validate() error {
	c = c.WithDefaults()
	u, err := url.Parse(c.APIBaseURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(u.Host, "*") {
		return fmt.Errorf("%w: security.github.api_base_url must be an HTTPS URL without credentials, query or fragment", types.ErrInvalidConfig)
	}
	if c.Enabled && strings.TrimSpace(c.ClientID) == "" {
		return fmt.Errorf("%w: security.github.client_id required when enabled", types.ErrInvalidConfig)
	}
	return nil
}
