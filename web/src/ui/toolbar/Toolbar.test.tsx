import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Toolbar } from "./Toolbar";

it("keeps its controls in order", () => {
  expect(renderToStaticMarkup(<Toolbar><b>one</b><i>two</i></Toolbar>)).toContain("<b>one</b><i>two</i>");
});

it("is a group only when it has a word", () => {
  expect(renderToStaticMarkup(<Toolbar>x</Toolbar>)).not.toContain("role=");
  const html = renderToStaticMarkup(<Toolbar label="Try">x</Toolbar>);
  const id = html.match(/aria-labelledby="([^"]+)"/)![1];
  expect(html).toContain(`<span id="${id}">Try</span>`);
});
