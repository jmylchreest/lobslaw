import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { JobSummary } from "./JobSummary";

it("says the sentence, lists the runs and keeps its status in the page", () => {
  const html = renderToStaticMarkup(<JobSummary bot="fern" sentence={[{ text: "Fern", strong: true }, { text: " starts now." }]}
    runs={[{ at: "2026-12-07T06:30:00Z", label: "Mon 7 Dec" }]} note="Asks first.">go</JobSummary>);
  expect(html).toContain("<b>Fern</b> starts now.");
  expect(html).toContain('<time dateTime="2026-12-07T06:30:00Z">Mon 7 Dec</time>');
  expect(html).toContain('role="status" tabindex="-1"></p>');
});
