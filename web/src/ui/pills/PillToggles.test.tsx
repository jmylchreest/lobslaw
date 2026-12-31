import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { PillToggles } from "./PillToggles";

it("presses what is selected and always shows the fixed one", () => {
  const html = renderToStaticMarkup(<PillToggles label="Back" fixed="A note, always" selected={["pdf"]} onToggle={() => {}}
    options={[{ value: "pdf", label: "PDF" }, { value: "csv", label: "CSV", name: "Spreadsheet" }]} />);
  expect(html).toContain("<legend>Back</legend>");
  expect(html).toContain('<span class="hb-pill-fixed">A note, always</span>');
  expect(html).toContain('<button type="button" aria-pressed="true">PDF</button>');
  expect(html).toContain('<button type="button" aria-label="Spreadsheet" aria-pressed="false">CSV</button>');
});
