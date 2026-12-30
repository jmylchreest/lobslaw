import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import type { JobRow } from "../../lib/jobRows";
import { JobSection } from "./JobSection";

const row: JobRow = { key: "scan", bot: "fern", hob: "Fern", title: "Scan <b>", to: "/threads/scan", detail: ["HOB-2", "Needs you"], end: "10 min", tone: "attention" };
const render = (rows: JobRow[], count?: number) => renderToStaticMarkup(<MemoryRouter><JobSection title="Running" count={count} rows={rows} empty="None." /></MemoryRouter>);

it("names each link by its title, and describes it with the rest", () => {
  const html = render([row], 1);
  expect(html).toContain('aria-label="Running, 1"');
  expect(html).toMatch(/<li class="hb-job-row attention"><a aria-labelledby="[^"]+-title" aria-describedby="[^"]+" href="\/threads\/scan"/);
  expect(html).toContain("<bdi>Scan &lt;b&gt;</bdi>");
  expect(html).toMatch(/class="sr-only" id="[^"]+">Fern</);
});

it("says when there is nothing, and counts only when asked", () => {
  const html = render([]);
  expect(html).toContain("<p>None.</p>");
  expect(html).not.toContain("<ul>");
  expect(html).toContain('aria-label="Running"');
});

it("isolates each part, so right-to-left words cannot reorder the rest", () => {
  const html = render([{ ...row, detail: ["HOB-2", "בדיקה", "3m ago"] }], 1);
  expect(html).toContain("<bdi>HOB-2</bdi> · <bdi>בדיקה</bdi> · <bdi>3m ago</bdi>");
});
