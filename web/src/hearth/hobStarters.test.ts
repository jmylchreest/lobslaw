import { expect, it } from "vitest";
import { hobStarters, startersFor } from "./hobStarters";

it("keeps catalog descriptions separate from agent instructions", () => {
  expect(hobStarters).toHaveLength(5);
  for (const starter of hobStarters) {
    expect(starter.description.length).toBeGreaterThan(0);
    expect(starter.description.length).toBeLessThan(100);
    expect(starter.description).not.toBe(starter.brief);
    expect(starter.brief.length).toBeGreaterThan(starter.description.length);
    expect(starter.first.length).toBeGreaterThan(0);
  }
});

it("gives the Code Reviewer repository rules and only GitHub read tools", () => {
  const starter = hobStarters.find(option => option.name === "Code Reviewer")!;
  expect(starter.job).toBe("Review pull requests against the repo's rules");
  expect(starter.tools).toEqual(["github_repos", "github_pull_requests", "github_pull_request", "github_pull_request_diff", "github_file"]);
  for (const instruction of ["large pull requests", "changed-file list with github_pull_request first", "file by file with github_pull_request_diff using path", "AGENTS.md", "CLAUDE.md", "CONTRIBUTING.md", "documentation they point to", "correctness", "security", "tests", "docs", "file and line", "keep findings short", "never claim to have run code"]) {
    expect(starter.brief).toContain(instruction);
  }
  expect(starter.first).toContain("Ask me for a PR link");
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
