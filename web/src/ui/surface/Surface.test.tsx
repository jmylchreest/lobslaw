import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Surface } from "./Surface";

it("holds what it is given", () => {
  expect(renderToStaticMarkup(<Surface>inside</Surface>)).toBe('<div class="hb-surface">inside</div>');
});
