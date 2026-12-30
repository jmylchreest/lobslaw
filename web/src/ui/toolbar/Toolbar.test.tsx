import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Toolbar } from "./Toolbar";

it("keeps its controls in order", () => {
  expect(renderToStaticMarkup(<Toolbar><b>one</b><i>two</i></Toolbar>)).toContain("<b>one</b><i>two</i>");
});
