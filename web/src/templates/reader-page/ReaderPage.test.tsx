import { renderToStaticMarkup } from "react-dom/server";
import { StaticRouter } from "react-router-dom";
import { expect, it } from "vitest";
import { ReaderPage } from "./ReaderPage";

const render = (node: React.ReactNode) => renderToStaticMarkup(<StaticRouter location="/">{node}</StaticRouter>);

it("owns one heading and places the tools, document and side panel", () => {
  const html = render(<ReaderPage title="Brief" eyebrow="Pip, today" back={{ to: "/artifacts", label: "All files" }}
    start="version" end="tools" bar="actions" aside="share panel"><p>Body</p></ReaderPage>);
  expect(html.match(/<h1/g)).toHaveLength(1);
  for (const words of ["Pip, today", "All files", "version", "tools", "actions", "share panel", "Body", "with-aside"]) expect(html).toContain(words);
});

it("keeps the status region ready before there is anything to say", () => {
  expect(render(<ReaderPage title="Brief" />)).toContain('role="status"></div>');
  expect(render(<ReaderPage title="Brief" status="Opening…" />)).toContain("Opening…");
});
