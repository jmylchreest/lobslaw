import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import type { UnderwayJob } from "../../lib/today";
import { RunningCard } from "./RunningCard";

const card = (jobs: UnderwayJob[]) => renderToStaticMarkup(<MemoryRouter><RunningCard jobs={jobs} /></MemoryRouter>);
const job = (id: string, fields: Partial<UnderwayJob> = {}): UnderwayJob => ({ id, bot: "fern", title: id, to: `/jobs/${id}`, ...fields });

it("says when nothing is running, and still leads to all jobs", () => {
  expect(card([])).toContain("Nothing running.");
  expect(card([])).toMatch(/href="\/jobs\?time=all"[^>]*>See all jobs<\/a>/);
});

it("shows a percent and its bar, or else the step", () => {
  const html = card([job("a", { percent: 40, step: "Step 1 of 2" }), job("b", { step: "Step 2 of 3" })]);
  expect(html).toContain('aria-label="a progress"');
  expect(html).toContain(">40%</span>");
  expect(html).toContain(">Step 2 of 3</span>");
});

it("shows four of many and counts the rest", () => {
  const html = card([..."abcdef"].map(id => job(id)));
  expect(html.match(/<li>/g)).toHaveLength(4);
  expect(html.replaceAll("<!-- -->", "")).toContain("And 2 more.");
});
