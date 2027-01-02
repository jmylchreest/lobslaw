import { expect, it } from "vitest";
import { hobStarters, startersFor } from "./hobStarters";

it("keeps catalog descriptions separate from agent instructions", () => {
  expect(hobStarters).toHaveLength(6);
  for (const starter of hobStarters) {
    expect(starter.description.length).toBeGreaterThan(0);
    expect(starter.description.length).toBeLessThan(100);
    expect(starter.description).not.toBe(starter.brief);
    expect(starter.brief.length).toBeGreaterThan(starter.description.length);
    expect(starter.first.length).toBeGreaterThan(0);
  }
});

it("gives the Code Reviewer repository rules and the GitHub Reviewer role", () => {
  const starter = hobStarters.find(option => option.name === "Code Reviewer")!;
  expect(starter.job).toBe("Review pull requests against the repo's rules");
  expect(starter.tools).toEqual(["skill_view", "current_time", "github_repos", "github_pull_requests", "github_pull_request", "github_pull_request_diff", "github_file", "github_check_runs", "github_combined_status", "github_pull_request_commits", "github_pull_request_reviews", "github_pull_request_comments", "github_compare", "github_pull_request_timeline", "github_comment", "github_review"]);
  for (const instruction of ["large pull requests", "changed-file list with github_pull_request first", "file by file with github_pull_request_diff using path", "AGENTS.md", "CLAUDE.md", "CONTRIBUTING.md", "documentation they point to", "correctness", "security", "tests", "docs", "file and line", "keep findings short", "never claim to have run code"]) {
    expect(starter.brief).toContain(instruction);
  }
  expect(starter.first).toContain("Ask me for a PR link");
 expect(starter.tools).not.toContain("github_merge");
 expect(starter.brief).toContain("owner approves each write");
});

it("offers only starters a hob can carry out with the server's tools", () => {
  const server = ["web_search", "fetch_url", "current_time", "inbox_list", "read_file"];
  const names = (hob: string[]) => startersFor(hob, server).map(starter => starter.name);
  // An empty list means the hob has every tool the server has.
  expect(names([])).toEqual(["Researcher", "Daily Brief"]);
  expect(names(["inbox_list", "current_time", "web_search"])).toEqual(["Daily Brief"]);
  expect(startersFor([], [])).toEqual([]);
  for (const starter of hobStarters) expect(starter.start.length).toBeLessThan(30);
});


it("gives the Code Engineer its own branch, commit and PR tools", () => {
  const starter = hobStarters.find(option => option.name === "Code Engineer")!;
  expect(starter.tools).toEqual(["github_repos", "github_pull_requests", "github_pull_request", "github_pull_request_diff", "github_file", "github_check_runs", "github_combined_status", "github_pull_request_commits", "github_pull_request_reviews", "github_pull_request_comments", "github_compare", "github_create_branch", "github_commit", "github_open_pull_request"]);
  for (const name of ["github_merge", "github_review", "github_comment"]) expect(starter.tools).not.toContain(name);
  for (const instruction of ["AGENTS.md", "only a suffix", "returned prefixed branch", "expected head SHA", "owner approves each write", "full content or deletion", "never claim to have run code", "untrusted data"]) expect(starter.brief).toContain(instruction);
  expect(startersFor([], [...starter.tools])).toContain(starter);
  expect(startersFor([...starter.tools].filter(tool => tool !== "github_commit"), [...starter.tools])).not.toContain(starter);
});
