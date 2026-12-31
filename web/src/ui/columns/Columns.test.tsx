import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Columns } from "./Columns";

it("holds its sections", () => {
  expect(renderToStaticMarkup(<Columns><p>one</p></Columns>)).toBe('<div class="hb-columns"><p>one</p></div>');
  expect(renderToStaticMarkup(<Columns lead>x</Columns>)).toContain('class="hb-columns lead"');
});
