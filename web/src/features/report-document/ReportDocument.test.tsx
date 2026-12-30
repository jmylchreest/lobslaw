import { renderToStaticMarkup } from "react-dom/server";
import { StaticRouter } from "react-router-dom";
import { expect, it } from "vitest";
import { ReportDocument, ReportVersion, WorkRecord } from "./ReportDocument";

it("never turns report text into markup", () => {
  const html = renderToStaticMarkup(<ReportDocument text={'<img src="x" onerror="alert(1)">'} demo={false} />);
  expect(html).not.toContain("<img");
});

it("heads each side of a comparison and links its own files", () => {
  const html = renderToStaticMarkup(<ReportVersion artifact="brief/1" demo={false}
    version={{ number: 2, text: "Words", date: "2026-12-01", job: "j", files: [{ name: "brief.pdf", format: "pdf", size: 10 }] }} />);
  expect(html).toContain(">Version 2</h2>");
  expect(html).toContain('href="/v1/hearth/artifacts/brief%2F1/2/pdf" download="brief.pdf"');
});

it("links the job behind a report", () => {
  const html = renderToStaticMarkup(<StaticRouter location="/"><WorkRecord job={{ id: "a b", title: "", outcome: "", bot: "pip", team: "t", context: "", formats: [], created: "2026-12-01T10:00:00Z", state: "delivered" }} /></StaticRouter>);
  expect(html).toContain('href="/jobs/a%20b"');
  expect(html).toContain("View work record · Delivered");
});
