import { expect, it } from "vitest";
import { hobStarters } from "./lib/hobStarters";
import { toolDisplayName } from "./toolNames";

it.each([
  ["post_hob_delivery", "Send to Files"],
  ["post_hob_progress", "Report progress"],
  ["fetch_url", "Read a web page"],
  ["web_search", "Search the web"],
  ["watch_create", "Set up a watch"],
  ["commitment_create", "Set a reminder"],
  ["schedule_create", "Set up a schedule"],
  ["current_time", "Check the time"],
  ["inbox_list", "Check its inbox"],
  ["read_file", "Read a file"],
  ["github_pull_request_diff", "Read pull request changes"],
  ["custom_tool-id", "Custom tool id"],
  ["toString", "ToString"],
  ["", "Unknown tool"],
])("names %s as %s", (id, name) => {
  expect(toolDisplayName(id)).toBe(name);
});

it("gives every starter tool a plain name", () => {
  for (const starter of hobStarters) {
    for (const id of starter.tools) {
      expect(toolDisplayName(id)).not.toBe(id);
      expect(toolDisplayName(id)).not.toContain("_");
    }
  }
});
