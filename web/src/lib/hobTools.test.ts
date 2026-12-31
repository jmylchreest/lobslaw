import { describe, expect, it } from "vitest";
import { hobUses, toolsSummary } from "./hobTools";

const catalogue = [{ name: "github_merge" }, { name: "memory_save" }, { name: "read_file" }, { name: "skill_view" }, { name: "tidy", kind: "prose_skill" }, { name: "web_search" }];
const lead = (tools: string[]) => ({ tools, is_coordinator: true });
const specialist = (tools: string[]) => ({ tools, is_coordinator: false });
const names = (bot: Parameters<typeof hobUses>[0]) => hobUses(bot, catalogue).tools.map(tool => tool.name).sort();

describe("what a hob may use", () => {
  it("treats an empty list as everything but GitHub writes", () => {
    expect(names(lead([]))).toEqual(["memory_save", "read_file", "skill_view", "tidy", "web_search"]);
  });

  it("leaves out tools only a lead may use", () => {
    expect(names(specialist([]))).not.toContain("memory_save");
    expect(hobUses(specialist(["memory_save", "memory_gone"]), catalogue)).toMatchObject({ tools: [], unlisted: [] });
    expect(toolsSummary(specialist(["memory_save", "read_file"]))).toBe("Can use: Read a file.");
  });

  it("trims stray spaces, so a named GitHub write still shows", () => {
    expect(names(specialist(["github_merge ", " read_file", ""]))).toEqual(["github_merge", "read_file"]);
    expect(toolsSummary(lead(["read_file ", "read_file"]))).toBe("Can use: Read a file.");
  });

  it("never reads a list of blanks as everything", () => {
    expect(hobUses(lead([" "]), catalogue)).toMatchObject({ every: false, tools: [] });
    expect(toolsSummary(lead([" "]))).toBe("Can use no tools.");
  });

  it("names what is not listed, and guides that cannot be read", () => {
    expect(hobUses(lead(["tidy", "learned-thing"]), catalogue)).toMatchObject({ unlisted: ["learned-thing"], unread: ["tidy"] });
    expect(hobUses(lead(["tidy", "skill_view"]), catalogue).unread).toEqual([]);
  });

  it("sums up a long list", () => {
    expect(toolsSummary(lead([]))).toBe("Can use every tool this node has, except its own GitHub write tools.");
    expect(toolsSummary(specialist([]))).toBe("Can use every tool this node has, except its own GitHub write tools, and tools kept for the lead.");
    expect(toolsSummary(lead(["web_search", "read_file", "fetch_url", "a", "b"]))).toBe("Can use: Search the web, Read a file, Read a web page and 2 more.");
  });
});
