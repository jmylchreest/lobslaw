import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { MultiSelect, toolOptions } from "./MultiSelect";

const catalogue = [
  { name: "skill_view", description: "Read a skill" },
  { name: "notify", description: "Send a message" },
  { name: "tidy-notes", description: "How to tidy notes", kind: "prose_skill" },
];

function picker(value: string[], loaded = true) {
  return renderToStaticMarkup(
    <MultiSelect label="Tools" options={toolOptions(catalogue)} value={value} onChange={() => {}} flagMissing={loaded} />,
  );
}

describe("toolOptions", () => {
  it("badges prose skills and keeps tools as they were", () => {
    const [view, , guide] = toolOptions(catalogue);
    expect(view).toEqual({ value: "skill_view", label: "Skill view", hint: "Read a skill" });
    expect(guide).toMatchObject({ value: "tidy-notes", tag: "Guide", requires: "skill_view" });
  });
});

describe("MultiSelect", () => {
  it("shows a selected prose skill as a guide and warns when skill_view is missing", () => {
    const html = picker(["tidy-notes"]);
    expect(html).toContain("Guide");
    expect(html).toContain("tidy-notes can only be read once skill_view is named in this list.");
  });

  it("stays quiet once skill_view is selected", () => {
    expect(picker(["skill_view", "tidy-notes"])).not.toContain("can only be read");
  });

  it("keeps a saved name missing from the catalogue visible as unavailable", () => {
    const html = picker(["removed-guide"]);
    expect(html).toContain("removed-guide");
    expect(html).toContain("Unavailable");
    expect(html).toContain("removed-guide is not installed on this node.");
  });

  it("does not flag names before the catalogue has loaded", () => {
    expect(picker(["removed-guide"], false)).not.toContain("Unavailable");
  });
});
