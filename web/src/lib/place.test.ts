import { expect, it } from "vitest";
import { placedLine } from "./place";

const rows = (...words: string[]) => words.map((textContent, id) => ({ id, textContent }));
const place = (line: number, text: string) => ({ line, text, offset: 40 });

it("finds a line by its words while the jobs above it are still loading", () => {
  expect(placedLine(rows("one", "two", "three"), place(4, "two"))?.id).toBe(1);
  expect(placedLine(rows("job", "step", "done", "one", "two", "three"), place(4, "two"))?.id).toBe(4);
});

it("picks the nearest of two lines with the same words", () => {
  expect(placedLine(rows("yes", "a", "b", "yes", "c"), place(4, "yes"))?.id).toBe(3);
  expect(placedLine(rows("yes", "a", "b", "yes", "c"), place(0, "yes"))?.id).toBe(0);
});

it("goes by number when the words have changed", () => {
  expect(placedLine(rows("one", "two", "three"), place(1, "gone"))?.id).toBe(1);
  expect(placedLine(rows("one"), place(5, "gone"))).toBeUndefined();
});
