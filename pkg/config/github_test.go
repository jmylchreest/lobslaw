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
		{"diff-min", GitHubConfig{MaxDiffBytes: 4 << 10}, true},
		{"diff-max", GitHubConfig{MaxDiffBytes: 1 << 20}, true},
		{"diff-negative", GitHubConfig{MaxDiffBytes: -1}, false},
		{"diff-too-small", GitHubConfig{MaxDiffBytes: (4 << 10) - 1}, false},
		{"diff-too-large", GitHubConfig{MaxDiffBytes: (1 << 20) + 1}, false},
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

// TestGitHubScopePatterns checks both scope lists through config validation.
func TestGitHubScopePatterns(t *testing.T) {
	for _, pattern := range []string{"alice/repo", "my-org/*", "Owner/Repo.Name_1", "", "alice", "/repo", "alice/", "*/*", "*/repo", "ali*/repo", "alice/re*", "alice/**", "alice/repo/extra", "alice/..", "../repo", " alice/repo", "alice/repo ", "alice/repo?ref=main", "alice/repö"} {
		for _, key := range []string{"include", "exclude"} {
			t.Run(key+"="+pattern, func(t *testing.T) {
				cfg := Config{}
				if key == "include" {
					cfg.Security.GitHub.Include = []string{pattern}
				} else {
					cfg.Security.GitHub.Exclude = []string{pattern}
				}
				valid := pattern == "alice/repo" || pattern == "my-org/*" || pattern == "Owner/Repo.Name_1"
				if err := cfg.Validate(); (err == nil) != valid {
					t.Fatalf("pattern validation: %v", err)
				}
			})
		}
	}
}

// TestGitHubDiffCapLoad checks that the byte cap survives config loading.
func TestGitHubDiffCapLoad(t *testing.T) {
	path := writeTempConfig(t, miniConfig+"\n[security.github]\nmax_diff_bytes = 8192\n")
	cfg, err := Load(LoadOptions{Path: path, SkipEnv: true})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Security.GitHub.MaxDiffBytes != 8192 {
		t.Fatalf("diff cap: %d", cfg.Security.GitHub.MaxDiffBytes)
	}
}
