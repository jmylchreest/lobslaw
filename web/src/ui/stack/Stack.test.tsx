import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Stack } from "./Stack";

it("wraps what it is given", () => {
  expect(renderToStaticMarkup(<Stack><b>a</b></Stack>)).toContain("<b>a</b>");
});
