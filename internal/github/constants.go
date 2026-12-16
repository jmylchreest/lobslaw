package github

import "time"

// GitHub API settings and response limits bound connector requests.
const (
	EgressRole           = "integration/github"
	APIVersion           = "2022-11-28"
	JSONAccept           = "application/vnd.github+json"
	DiffAccept           = "application/vnd.github.diff"
	MaxDiffBytes         = 64 << 10
	MaxFileBytes         = 256 << 10
	MaxRepositories      = 500
	MaxInstallations     = 20
	MaxChangedFiles      = 100
	MaxPullRequests      = 50
	MaxReviewItems       = 100
	MaxWriteBytes        = 64 << 10
	MaxInlineComments    = 50
	MaxCommitFiles       = 50
	MaxCommitBytes       = MaxWriteBytes
	MaxCommitPathBytes   = maxPathBytes
	MaxBranchBytes       = 255
	BranchPrefixFormat   = "hob/%s/"
	userBranchSpace      = "_user"
	gitFileMode          = "100644"
	repositoryRouteParts = 5
	headSHABytes         = 40
	responseLimit        = 1 << 20
	requestTimeout       = 30 * time.Second
	maxFlowLifetime      = 15 * time.Minute
	flowResultTTL        = 15 * time.Minute
	maxPendingFlows      = 100
	maxPathBytes         = 4096
	maxRefBytes          = 1024
	pageSize             = 100
	maxLoginBytes        = 100
	maxTimelineRequests  = 3
	maxNodeIDBytes       = 100
	maxEventIDBytes      = 19
	maxTimelinePage      = 1000
	credentialScope      = "github:read"
	diffTruncationMarker = "\n[GitHub diff truncated at byte limit. List changed files with github_pull_request, then fetch diffs per file with github_pull_request_diff using path.]\n"
)
