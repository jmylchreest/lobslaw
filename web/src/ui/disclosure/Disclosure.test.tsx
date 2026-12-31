import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Disclosure } from "./Disclosure";

it("starts closed, with its contents in the page", () => {
  const html = renderToStaticMarkup(<Disclosure summary="More">inside</Disclosure>);
  expect(html).toContain("<details class=\"hb-disclosure\">");
  expect(html).toContain("inside");
});
