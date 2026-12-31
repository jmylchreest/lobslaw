import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Meter } from "./Meter";

it("draws a bar only where there is a limit, and never past it", () => {
  expect(renderToStaticMarkup(<Meter label="Tool calls" text="30 of 25" value={30} max={25} />)).toContain('<progress aria-label="Tool calls" aria-valuetext="30 of 25" value="25" max="25">');
  for (const max of [0, undefined]) expect(renderToStaticMarkup(<Meter label="Data sent" text="1 KB, no limit" value={1000} max={max} />)).not.toContain("<progress");
});
