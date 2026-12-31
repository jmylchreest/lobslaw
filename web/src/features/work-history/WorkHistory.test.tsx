import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import { labels, type Job } from "../../hearth/model";
import { WorkHistory } from "./WorkHistory";

const history = (jobs: Job[]) => renderToStaticMarkup(<MemoryRouter><WorkHistory jobs={jobs} /></MemoryRouter>);

it("links each job with where it got to", () => {
  const html = history([{ id: "scan", title: "Pricing scan", state: "delivered" } as Job]);
  expect(html).toMatch(/href="\/jobs\/scan"[^>]*>Pricing scan<\/a>/);
  expect(html).toContain(`<span>${labels.delivered}</span>`);
});

it("says when there are none", () => {
  expect(history([])).toContain("No jobs yet.");
});
