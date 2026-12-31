import { readFileSync } from "node:fs";
import { expect, it } from "vitest";

it("takes its colours from tokens", () => {
  const css = readFileSync(new URL("./callout.css", import.meta.url), "utf8");
  expect(css).toContain("var(--hb-callout)");
  expect(css).not.toMatch(/#[0-9a-f]{3,8}\b/i);
});
