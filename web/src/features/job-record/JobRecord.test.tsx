import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import { JobRecord } from ".";

it("lists what happened, with a named link where a row has one", () => {
  const html = renderToStaticMarkup(<MemoryRouter><JobRecord title="What Fern has done" empty="Nothing yet." rows={[
    { key: "a", mark: "waiting", title: "Needs your answer", end: "Waiting" },
    { key: "b", mark: "file", title: "Report", detail: "Version 1", link: { to: "/inbox/d", label: "Read", name: "Read Report" } },
  ]} /></MemoryRouter>);
  expect(html).toContain('<span class="hb-job-mark" data-mark="waiting" aria-hidden="true">');
  expect(html).toContain('<span class="hb-job-status" data-mark="waiting">Waiting</span>');
  expect(html).toMatch(/aria-label="Read Report"[^>]*href="\/inbox\/d"/);
});

it("says when there is nothing yet", () => {
  expect(renderToStaticMarkup(<JobRecord title="Steps" empty="Nothing yet." rows={[]} />)).toContain("<p>Nothing yet.</p>");
});
