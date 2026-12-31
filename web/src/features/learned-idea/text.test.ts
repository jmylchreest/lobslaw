import { expect, it } from "vitest";
import { parts, prose } from "./text";

it("counts a long gap in one row and keeps short ones", () => {
  expect(parts(`a\n\n\nb${"\n".repeat(6000)}c`)).toEqual([
    { text: "a\n\n\nb", marked: false }, { blank: 5999, text: "", marked: false }, { text: "c", marked: false },
  ]);
  expect(prose(`a${"\u00a0".repeat(300)}b\u2800c`)).toBe("a [300 spaces] b\\u{2800}c");
  expect(prose(`a${"\n\u2800".repeat(8)}\nb${" ".repeat(400)}c`)).toBe("a\n[8 blank lines]\nb [400 spaces] c");
});

it("keeps marked lines apart", () => {
  expect(parts("a\nb\nc", new Set([1]))).toEqual([{ text: "a", marked: false }, { text: "b", marked: true }, { text: "c", marked: false }]);
});
