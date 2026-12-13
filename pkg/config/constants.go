package config

// DefaultGitHubAPIBaseURL is the public GitHub REST API origin.
const DefaultGitHubAPIBaseURL = "https://api.github.com"

// MinServiceTokenBytes prevents short credentials from weakening inbox authentication.
const MinServiceTokenBytes = 32

// MaxServiceNameBytes keeps service attribution within the bounded inbox projection.
const MaxServiceNameBytes = 63
