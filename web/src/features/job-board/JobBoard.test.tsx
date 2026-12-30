import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { JobBoard } from ".";

const order = (stacked: boolean) => [...renderToStaticMarkup(<JobBoard stacked={stacked} talk="T" record="R" brief="B" />).matchAll(/>([TRB])</g)].map(m => m[1]).join("");

it("reads talk first side by side, and last when stacked", () => {
  expect(order(false)).toBe("TRB");
  expect(order(true)).toBe("RBT");
});
