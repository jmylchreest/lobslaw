import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { DeleteHob } from "./DeleteHob";

const card = (leads?: string) => renderToStaticMarkup(<DeleteHob name="Fern" leads={leads} onDelete={() => {}}
  loadImpact={async () => ({ queued_jobs: 0, schedules: 0, held_jobs: 0 })} />);

it("hides delete for the hob that leads the team", () => {
  expect(card("Garden")).toContain("Fern leads Garden; give that team another lead");
  expect(card("Garden")).not.toContain("<button");
});

it("offers delete behind a confirmation for everyone else", () => {
  expect(card()).toContain("Delete hob…");
  expect(card()).not.toContain("leads");
});
