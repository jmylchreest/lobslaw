import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { KeepFocus } from "./KeepFocus";

it("adds no box or role of its own round the list", () => {
  expect(renderToStaticMarkup(<KeepFocus><a href="/a">A</a></KeepFocus>)).toBe('<div class="hb-keep-focus"><a href="/a">A</a></div>');
});
