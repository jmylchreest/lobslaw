const toolNames = new Map<string, string>([
  ["post_hob_delivery", "Send to Files"],
  ["post_hob_progress", "Report progress"],
  ["fetch_url", "Read a web page"],
  ["web_search", "Search the web"],
  ["watch_create", "Set up a watch"],
  ["commitment_create", "Set a reminder"],
  ["schedule_create", "Set up a schedule"],
  ["current_time", "Check the time"],
  ["inbox_list", "Check its inbox"],
  ["inbox_read", "Read an inbox message"],
  ["read_file", "Read a file"],
  ["github_repos", "List GitHub repositories"],
  ["github_pull_requests", "List pull requests"],
  ["github_pull_request", "Read a pull request"],
  ["github_pull_request_diff", "Read pull request changes"],
  ["github_file", "Read a GitHub file"],
  ["github_check_runs", "Read check runs"],
  ["github_combined_status", "Read commit status"],
  ["github_pull_request_commits", "Read pull request commits"],
  ["github_pull_request_reviews", "Read pull request reviews"],
  ["github_pull_request_comments", "Read pull request comments"],
  ["github_compare", "Compare GitHub refs"],
  ["github_comment", "Comment on GitHub"],
  ["github_review", "Review on GitHub"],
  ["github_merge", "Merge a pull request"],
  ["github_create_branch", "Create a GitHub branch"],
  ["github_commit", "Commit GitHub changes"],
  ["github_open_pull_request", "Open a pull request"],
]);

export function toolDisplayName(id: string): string {
  const known = toolNames.get(id);
  if (known) return known;
  const words = id.replace(/[_-]+/g, " ").trim();
  return words ? words[0].toUpperCase() + words.slice(1) : "Unknown tool";
}
