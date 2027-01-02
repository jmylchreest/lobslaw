import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { DownloadButton } from "./DownloadButton";

const pdf = { name: "brief.pdf", format: "pdf", size: 10 }, csv = { name: "brief.csv", format: "csv", size: 10 };

it("links one file at once, through the shared address for a shared report", () => {
  const html = renderToStaticMarkup(<DownloadButton artifact="brief" version={1} files={[pdf]} shared />);
  expect(html).toContain('href="/v1/hearth/shared/brief/1/pdf" download="brief.pdf"');
  expect(html).toContain('<span class="hb-btn-text">Download .pdf</span>');
  expect(html).not.toContain('sr-only');
});

it("offers a list for several files and nothing for none", () => {
  const html = renderToStaticMarkup(<DownloadButton artifact="brief" version={1} files={[pdf, csv]} />);
  expect(html).toContain('aria-expanded="false"');
  expect(html).toContain('<span class="hb-btn-text">Download</span>');
  expect(renderToStaticMarkup(<DownloadButton artifact="brief" version={1} />)).toBe("");
});

it("labels the desktop report download with its format", () => {
  const html = renderToStaticMarkup(<DownloadButton artifact="brief" version={2} files={[csv]} report tone="primary" />);
  expect(html).toContain('class="hb-btn primary"');
  expect(html).toContain('<span class="hb-btn-text">Download report (.csv)</span>');
});
