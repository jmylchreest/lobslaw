import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { CardGrid } from "./CardGrid";

it("lists each card as one item", () => {
  const html = renderToStaticMarkup(<CardGrid>{[<b key="a">a</b>, <b key="b">b</b>]}</CardGrid>);
  expect(html).toContain("<ul");
  expect(html).toContain("<li><b>a</b></li><li><b>b</b></li>");
});
