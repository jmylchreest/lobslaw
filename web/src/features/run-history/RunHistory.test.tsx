import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import { CheckHistory, RunHistory } from "./RunHistory";

const render = (node: React.ReactNode) => renderToStaticMarkup(<MemoryRouter>{node}</MemoryRouter>);

it("links kept jobs and says when one is gone", () => {
  const html = render(<RunHistory zone="UTC" keptJobs={new Set(["kept"])} history={[{ at: "2026-12-30T09:00:00Z", outcome: "queued", job: "kept" }, { at: "2026-12-29T09:00:00Z", outcome: "queued", job: "old" }]} />);
  expect(html).toContain('href="/jobs/kept"');
  expect(html).toContain("job no longer kept");
});

it("lists checks newest first, in the zone given", () => {
  const html = render(<CheckHistory zone="Asia/Tokyo" history={[{ at: "2026-12-30T00:00:00Z", status: "older" }, { at: "2026-12-30T01:00:00Z", status: "newer" }]} />);
  expect(html).toContain('<details class="hb-run-history">');
  expect(html.indexOf("newer")).toBeLessThan(html.indexOf("older"));
  expect(html).toMatch(/10:00[^<]*(<!-- -->)? · /);
});

it("shows nothing without any", () => {
  expect(render(<><RunHistory zone="UTC" keptJobs={new Set()} history={[]} /><CheckHistory zone="UTC" history={undefined} /></>)).toBe("");
});
