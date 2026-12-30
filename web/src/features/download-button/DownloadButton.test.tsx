import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { DownloadButton } from "./DownloadButton";

const pdf = { name: "brief.pdf", format: "pdf", size: 10 }, csv = { name: "brief.csv", format: "csv", size: 10 };

it("links one file at once, through the shared address for a shared report", () => {
  const html = renderToStaticMarkup(<DownloadButton artifact="brief" version={1} files={[pdf]} shared />);
  expect(html).toContain('href="/v1/hearth/shared/brief/1/pdf" download="brief.pdf"');
  expect(html).toContain('aria-label="Download brief.pdf"');
});

it("offers a list for several files and nothing for none", () => {
  expect(renderToStaticMarkup(<DownloadButton artifact="brief" version={1} files={[pdf, csv]} />)).toContain('aria-expanded="false"');
  expect(renderToStaticMarkup(<DownloadButton artifact="brief" version={1} />)).toBe("");
});
