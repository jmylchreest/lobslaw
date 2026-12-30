import { describe, expect, it } from "vitest";
import { guideBlocked, toolRows, toolsSummary, toolsWith } from "./hobTools";

const catalogue = [{ name: "github_merge" }, { name: "memory_save" }, { name: "read_file" }, { name: "skill_view" }, { name: "tidy", kind: "prose_skill" }, { name: "web_search" }];
const lead = (tools: string[]) => ({ tools, is_coordinator: true });
const on = (tools: string[]) => toolRows(lead(tools), catalogue).filter(row => row.on).map(row => row.name);

describe("a hob's tools", () => {
  it("treats an empty list as everything but GitHub writes", () => {
    expect(on([])).not.toContain("github_merge");
    expect(on([])).toContain("web_search");
  });

  it("never grants a GitHub write by turning another tool off", () => {
    expect(toolsWith(lead([]), catalogue, "read_file", false)).toEqual(["memory_save", "skill_view", "tidy", "web_search"]);
  });

  it("grants a GitHub write only when it is switched on", () => {
    expect(toolsWith(lead([]), catalogue, "github_merge", true)).toContain("github_merge");
  });

  it("will not empty the list, which would allow everything again", () => {
    expect(toolsWith(lead(["read_file"]), catalogue, "read_file", false)).toBeUndefined();
  });

  it("keeps a name that is not installed until it is switched off", () => {
    const tools = ["gone", "read_file"];
    expect(toolRows(lead(tools), catalogue).at(-1)).toMatchObject({ name: "gone", on: true, hint: expect.stringContaining("Not installed") });
    expect(toolsWith(lead(tools), catalogue, "web_search", true)).toEqual(["gone", "read_file", "web_search"]);
    expect(toolsWith(lead(tools), catalogue, "gone", false)).toEqual(["read_file"]);
  });

  it("leaves memory tools out for a hob that does not lead", () => {
    expect(toolRows({ tools: [], is_coordinator: false }, catalogue).map(row => row.name)).not.toContain("memory_save");
  });

  it("says when a guide has no way to be read", () => {
    expect(guideBlocked(toolRows(lead(["tidy"]), catalogue), catalogue)).toBe(true);
    expect(guideBlocked(toolRows(lead(["tidy", "skill_view"]), catalogue), catalogue)).toBe(false);
  });

  it("sums up what a hob can use in a line", () => {
    expect(toolsSummary({ tools: [] })).toBe("Can use the usual tools.");
    expect(toolsSummary({ tools: ["web_search", "read_file", "fetch_url", "a", "b"] })).toBe("Can use: Search the web, Read a file, Read a web page and 2 more.");
  });
});
