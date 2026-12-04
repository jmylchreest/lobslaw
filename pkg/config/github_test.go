package config

import "testing"

func TestGitHubConfig(t *testing.T) {
	if got := (GitHubConfig{}).WithDefaults().APIBaseURL; got != DefaultGitHubAPIBaseURL {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		name  string
		c     GitHubConfig
		valid bool
	}{
		{"disabled", GitHubConfig{}, true},
		{"enabled", GitHubConfig{Enabled: true, ClientID: "Iv1.app"}, true},
		{"missing-client", GitHubConfig{Enabled: true}, false},
		{"http", GitHubConfig{APIBaseURL: "http://api.github.com"}, false},
		{"credentials", GitHubConfig{APIBaseURL: "https://secret@api.github.com"}, false},
		{"query", GitHubConfig{APIBaseURL: "https://api.github.com?secret=value"}, false},
		{"fragment", GitHubConfig{APIBaseURL: "https://api.github.com#fragment"}, false},
		{"wildcard", GitHubConfig{APIBaseURL: "https://*.github.com"}, false},
		{"test-server", GitHubConfig{Enabled: true, ClientID: "Iv1.app", APIBaseURL: "https://127.0.0.1:1234"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.c.Validate(); (err == nil) != tc.valid {
				t.Fatalf("validation: %v", err)
			}
			cfg := Config{}
			cfg.Security.GitHub = tc.c
			if err := cfg.Validate(); (err == nil) != tc.valid {
				t.Fatalf("config validation: %v", err)
			}
		})
	}
}
