import { renderToStaticMarkup } from "react-dom/server";
import { StaticRouter } from "react-router-dom";
import { expect, it } from "vitest";
import { ButtonLink } from "./ButtonLink";

it("routes within the console and downloads files", () => {
  const html = renderToStaticMarkup(<StaticRouter location="/">
    <ButtonLink to="/artifacts" icon="back" iconOnly>All files</ButtonLink>
    <ButtonLink href="/v1/file" download="brief.pdf">Download</ButtonLink>
  </StaticRouter>);
  expect(html).toContain('href="/artifacts"');
  expect(html).toContain('<span class="sr-only">All files</span>');
  expect(html).toContain('href="/v1/file" download="brief.pdf"');
});
