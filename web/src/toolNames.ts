const toolNames = new Map<string, string>([
  ["post_hob_delivery", "Send to your Inbox"],
  ["post_hob_progress", "Report progress"],
  ["fetch_url", "Read a web page"],
  ["web_search", "Search the web"],
  ["watch_create", "Set up a watch"],
  ["current_time", "Check the time"],
  ["inbox_list", "Check your Inbox"],
  ["inbox_read", "Read an Inbox message"],
  ["read_file", "Read a file"],
  ["github_repos", "List GitHub repositories"],
  ["github_pull_requests", "List pull requests"],
  ["github_pull_request", "Read a pull request"],
  ["github_pull_request_diff", "Read pull request changes"],
  ["github_file", "Read a GitHub file"],
]);

export function toolDisplayName(id: string): string {
  const known = toolNames.get(id);
  if (known) return known;
  const words = id.replace(/[_-]+/g, " ").trim();
  return words ? words[0].toUpperCase() + words.slice(1) : "Unknown tool";
}
