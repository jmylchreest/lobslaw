import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Inline } from "./Inline";

it("is a group only when it has a word", () => {
  expect(renderToStaticMarkup(<Inline>x</Inline>)).not.toContain("role=");
  const html = renderToStaticMarkup(<Inline label="Try">x</Inline>);
  const id = html.match(/aria-labelledby="([^"]+)"/)![1];
  expect(html).toContain(`<span id="${id}">Try</span>`);
});
